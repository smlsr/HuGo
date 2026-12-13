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

// notificationsMemoryStore is a transactional ports.Tx + seed.Store test double
// that stores arbitrary entity tables keyed by natural key to verify idempotent
// seeding and --reset semantics for 283-notification-endpoints.yaml.
type notificationsMemoryStore struct {
	mu     sync.Mutex
	tables map[string]map[string]seed.Record
}

func newNotificationsMemoryStore() *notificationsMemoryStore {
	return &notificationsMemoryStore{
		tables: make(map[string]map[string]seed.Record),
	}
}

func (s *notificationsMemoryStore) InTx(ctx context.Context, fn func(context.Context) error) error {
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

func (s *notificationsMemoryStore) Upsert(_ context.Context, section seed.Section, record seed.Record) (bool, error) {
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
	if existing, ok := s.tables[section.Entity][nk]; ok {
		changed := false
		merged := maps.Clone(existing)
		for k, v := range record {
			if cur, exists := existing[k]; !exists || !reflect.DeepEqual(cur, v) {
				merged[k] = v
				changed = true
			}
		}
		if !changed {
			return false, nil
		}
		s.tables[section.Entity][nk] = merged
		return true, nil
	}
	s.tables[section.Entity][nk] = maps.Clone(record)
	return true, nil
}

func (s *notificationsMemoryStore) Reset(_ context.Context, entity string, _ bool) (int, error) {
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

func findSectionRecord(m seed.Manifest, entity string, match map[string]string) (seed.Record, bool) {
	for _, sec := range m.NormalizedSections() {
		if sec.Entity != entity {
			continue
		}
		for _, rec := range sec.Records {
			allMatch := true
			for k, want := range match {
				if fmt.Sprint(rec[k]) != want {
					allMatch = false
					break
				}
			}
			if allMatch {
				return rec, true
			}
		}
	}
	return nil, false
}

func TestFindSectionRecord_SingleEntityAndMultiSection(t *testing.T) {
	singleEntity := seed.Manifest{
		Version:    1,
		Name:       "020-accounts",
		Entity:     "accounts",
		NaturalKey: []string{"slug"},
		Records: []seed.Record{
			{"id": "01J0000000000000000000ACME", "slug": "acme", "name": "Acme Robotics", "plan_id": "pro"},
		},
	}
	gotAcct, ok := findSectionRecord(singleEntity, "accounts", map[string]string{"slug": "acme"})
	if !ok {
		t.Fatal("findSectionRecord failed to match single-entity Manifest{Entity: accounts, Records: ...}")
	}
	if fmt.Sprint(gotAcct["id"]) != "01J0000000000000000000ACME" {
		t.Fatalf("single-entity record id = %v, want 01J0000000000000000000ACME", gotAcct["id"])
	}

	multiSection := seed.Manifest{
		Version: 1,
		Name:    "030-users",
		Sections: []seed.Section{
			{
				Entity:     "memberships",
				NaturalKey: []string{"account_id", "user_id"},
				Records: []seed.Record{
					{"account_id": "01J0000000000000000000ACME", "user_id": "01J00000000000000000ACME01", "created_at": "2026-01-01T00:00:00Z"},
				},
			},
		},
	}
	gotMem, ok := findSectionRecord(multiSection, "memberships", map[string]string{
		"account_id": "01J0000000000000000000ACME",
		"user_id":    "01J00000000000000000ACME01",
	})
	if !ok {
		t.Fatal("findSectionRecord failed to match multi-section composite key")
	}
	if fmt.Sprint(gotMem["created_at"]) != "2026-01-01T00:00:00Z" {
		t.Fatalf("multi-section record created_at = %v, want 2026-01-01T00:00:00Z", gotMem["created_at"])
	}
}

func TestAC4_SeedNotificationEndpointsIdempotent(t *testing.T) {
	ctx := context.Background()
	manifestsDir := filepath.Join(notifyRepoRoot(t), "seed", "manifests")
	fsys := os.DirFS(manifestsDir)

	// 1) Validate the real seed/manifests directory including 000-index.yaml and 283-notification-endpoints.yaml.
	if err := seed.ValidateDir(fsys); err != nil {
		t.Fatalf("seed.ValidateDir(%s): %v", manifestsDir, err)
	}

	store := newNotificationsMemoryStore()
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

	// 4) Verify seeded owner membership, human endpoints, canonical companion exclusion, and Ed25519 keys.
	memberships := store.tables["memberships"]
	if _, ok := memberships["01J0000000000000000000ACME|01J00000000000000000ACME01"]; !ok {
		t.Fatalf("missing seeded owner@acme.test membership row in 283-notification-endpoints.yaml: %+v", memberships)
	}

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
	//    copies of acme, owner@acme.test, owner membership, and acme-companion-01
	//    must match byte-for-byte across both single-entity and multi-section manifests.
	m283, ok := loadManifestFromDisk(t, filepath.Join(manifestsDir, "283-notification-endpoints.yaml"))
	if !ok {
		t.Fatal("283-notification-endpoints.yaml not found")
	}
	mirrors := []struct {
		parentFile string
		entity     string
		match      map[string]string
	}{
		{"020-accounts.yaml", "accounts", map[string]string{"slug": "acme"}},
		{"030-users.yaml", "users", map[string]string{"email": "owner@acme.test"}},
		{"030-users.yaml", "memberships", map[string]string{
			"account_id": "01J0000000000000000000ACME",
			"user_id":    "01J00000000000000000ACME01",
		}},
		{"210-devices.yaml", "devices", map[string]string{"name": "acme-companion-01"}},
	}
	for _, mc := range mirrors {
		parent, exists := loadManifestFromDisk(t, filepath.Join(manifestsDir, mc.parentFile))
		if !exists {
			continue
		}
		wantRec, ok := findSectionRecord(parent, mc.entity, mc.match)
		if !ok {
			t.Fatalf("%s missing %s matching %v", mc.parentFile, mc.entity, mc.match)
		}
		gotRec, ok := findSectionRecord(m283, mc.entity, mc.match)
		if !ok {
			t.Fatalf("283-notification-endpoints.yaml missing mirrored %s matching %v", mc.entity, mc.match)
		}
		if !reflect.DeepEqual(gotRec, wantRec) {
			t.Errorf("283-notification-endpoints.yaml copy of %s[%v] drifted from %s:\ngot:  %#v\nwant: %#v",
				mc.entity, mc.match, mc.parentFile, gotRec, wantRec)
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

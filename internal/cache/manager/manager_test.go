package manager

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	storeprodcap "github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap/conformance"
)

const (
	testAcmeAccountID   = conformance.AcmeAccountID
	testGlobexAccountID = conformance.GlobexAccountID
	testDeviceAcme1     = "01J0DEV0000000000000000001"
	testDeviceAcme2     = "01J0DEV0000000000000000002"
	testDeviceGlobex1   = "01J0DEV0000000000000000003"
)

func shaOf(label string) string {
	sum := sha256.Sum256([]byte(label))
	return hex.EncodeToString(sum[:])
}

func openTestManager(t *testing.T, opts ...func(*Config)) (*Manager, string, string) {
	t.Helper()
	ctx := context.Background()
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "hugod.db")

	sqlDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql.Open sqlite: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })

	if err := storeprodcap.MigrateSQLite(ctx, sqlDB); err != nil {
		t.Fatalf("MigrateSQLite: %v", err)
	}
	st, err := storeprodcap.New(sqlDB, storeprodcap.DialectSQLite)
	if err != nil {
		t.Fatalf("storeprodcap.New: %v", err)
	}

	cacheDir := filepath.Join(tmp, "cache")
	authDir := filepath.Join(tmp, ProtectedAuthProfilesDir)
	cfg := Config{
		Store:           st,
		CacheDir:        cacheDir,
		AuthProfilesDir: authDir,
		IsHost:          false,
	}
	for _, fn := range opts {
		fn(&cfg)
	}
	mgr, err := New(cfg)
	if err != nil {
		t.Fatalf("manager.New: %v", err)
	}
	if err := mgr.EnsureLayout(); err != nil {
		t.Fatalf("EnsureLayout: %v", err)
	}
	return mgr, cacheDir, authDir
}

func TestConformanceCacheManager(t *testing.T) {
	oldestSHA := shaOf("conformance-oldest")
	pinnedSHA := shaOf("conformance-pinned")
	newerSHA := shaOf("conformance-newer")

	conformance.RunCacheManagerSuite(t, conformance.CacheManagerFixture{
		NewManager: func(t *testing.T) prodcap.CacheManager {
			mgr, _, _ := openTestManager(t)
			acmeCtx := ports.WithAccount(context.Background(), testAcmeAccountID)
			base := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

			if _, err := mgr.PutPolicy(acmeCtx, PolicyUpdate{
				DeviceID:      testDeviceAcme1,
				DefaultTier:   prodcap.StorageTierCloud,
				CacheCapBytes: 1000,
			}); err != nil {
				t.Fatalf("PutPolicy: %v", err)
			}
			objs := []prodcap.StorageObject{
				{
					DeviceID:       testDeviceAcme1,
					BlobSHA:        oldestSHA,
					Category:       prodcap.CategoryBrowserCache,
					Tier:           prodcap.StorageTierLocalCache,
					SizeBytes:      400,
					Pinned:         false,
					CloudSynced:    true,
					LastAccessedAt: base,
				},
				{
					DeviceID:       testDeviceAcme1,
					BlobSHA:        pinnedSHA,
					Category:       prodcap.CategoryArtifacts,
					Tier:           prodcap.StorageTierLocalCache,
					SizeBytes:      300,
					Pinned:         false,
					CloudSynced:    true,
					LastAccessedAt: base.Add(1 * time.Minute),
				},
				{
					DeviceID:       testDeviceAcme1,
					BlobSHA:        newerSHA,
					Category:       prodcap.CategoryLogsTemp,
					Tier:           prodcap.StorageTierLocalCache,
					SizeBytes:      200,
					Pinned:         false,
					CloudSynced:    true,
					LastAccessedAt: base.Add(2 * time.Minute),
				},
			}
			for _, obj := range objs {
				if _, err := mgr.WriteLocalObject(acmeCtx, obj, make([]byte, obj.SizeBytes)); err != nil {
					t.Fatalf("WriteLocalObject(%s): %v", obj.BlobSHA, err)
				}
			}
			return mgr
		},
		DeviceID:       testDeviceAcme1,
		OldestBlobSHA:  oldestSHA,
		PinnedBlobSHA:  pinnedSHA,
		CapForEviction: 500,
	})
}

func TestAC1_LRUEvictionSkipsPinnedUnsyncedAndAuthProfiles(t *testing.T) {
	mgr, _, authDir := openTestManager(t)
	ctx := ports.WithAccount(context.Background(), testAcmeAccountID)
	base := time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)

	// Populate protected browser_auth_profiles files outside cache categories.
	authFile := filepath.Join(authDir, "atlas-cookies.sqlite")
	authPayload := []byte("protected-browser-session-cookies-never-delete")
	if err := os.WriteFile(authFile, authPayload, 0o600); err != nil {
		t.Fatalf("write auth profile file: %v", err)
	}

	// Set cap to 500 bytes.
	if err := mgr.SetCap(ctx, testDeviceAcme1, 500); err != nil {
		t.Fatalf("SetCap: %v", err)
	}

	oldestSHA := shaOf("ac1-oldest")
	secondSHA := shaOf("ac1-second")
	pinnedSHA := shaOf("ac1-pinned")
	unsyncedSHA := shaOf("ac1-unsynced")
	newestSHA := shaOf("ac1-newest")

	// Total local_cache = 250 + 250 + 200 + 150 + 150 = 1000 bytes (> 500 cap).
	items := []prodcap.StorageObject{
		{
			DeviceID:       testDeviceAcme1,
			BlobSHA:        oldestSHA,
			Category:       prodcap.CategoryBrowserCache,
			Tier:           prodcap.StorageTierLocalCache,
			SizeBytes:      250,
			Pinned:         false,
			CloudSynced:    true,
			LastAccessedAt: base,
		},
		{
			DeviceID:       testDeviceAcme1,
			BlobSHA:        secondSHA,
			Category:       prodcap.CategoryLogsTemp,
			Tier:           prodcap.StorageTierLocalCache,
			SizeBytes:      250,
			Pinned:         false,
			CloudSynced:    true,
			LastAccessedAt: base.Add(1 * time.Minute),
		},
		{
			DeviceID:       testDeviceAcme1,
			BlobSHA:        pinnedSHA,
			Category:       prodcap.CategoryArtifacts,
			Tier:           prodcap.StorageTierLocalCache,
			SizeBytes:      200,
			Pinned:         true,
			CloudSynced:    true,
			LastAccessedAt: base.Add(-10 * time.Minute), // older than all, yet pinned!
		},
		{
			DeviceID:       testDeviceAcme1,
			BlobSHA:        unsyncedSHA,
			Category:       prodcap.CategoryRecordings,
			Tier:           prodcap.StorageTierLocalCache,
			SizeBytes:      150,
			Pinned:         false,
			CloudSynced:    false, // unsynced must not be evicted!
			LastAccessedAt: base.Add(-5 * time.Minute),
		},
		{
			DeviceID:       testDeviceAcme1,
			BlobSHA:        newestSHA,
			Category:       prodcap.CategoryOfflineDB,
			Tier:           prodcap.StorageTierLocalCache,
			SizeBytes:      150,
			Pinned:         false,
			CloudSynced:    true,
			LastAccessedAt: base.Add(5 * time.Minute),
		},
	}
	for _, it := range items {
		if _, err := mgr.WriteLocalObject(ctx, it, make([]byte, it.SizeBytes)); err != nil {
			t.Fatalf("WriteLocalObject: %v", err)
		}
	}

	ev, err := mgr.RunEviction(ctx, testDeviceAcme1)
	if err != nil {
		t.Fatalf("RunEviction: %v", err)
	}
	if !ev.ProtectedAuthProfilesKept {
		t.Fatalf("expected ProtectedAuthProfilesKept=true")
	}
	// Evicting oldestSHA (250) + secondSHA (250) drops 1000 -> 500 <= cap (500).
	if ev.EvictedCount != 2 || ev.FreedBytes != 500 || ev.RemainingBytes != 500 {
		t.Fatalf("unexpected eviction result: %+v", ev)
	}
	if ev.SkippedPinned != 1 || ev.SkippedUnsynced != 1 {
		t.Fatalf("expected SkippedPinned=1 SkippedUnsynced=1, got %+v", ev)
	}

	// Verify evicted files were removed from disk while survivors remain.
	for _, evicted := range []struct {
		cat prodcap.StorageCategory
		sha string
	}{
		{prodcap.CategoryBrowserCache, oldestSHA},
		{prodcap.CategoryLogsTemp, secondSHA},
	} {
		p, err := mgr.LocalObjectPath(evicted.cat, evicted.sha)
		if err != nil {
			t.Fatalf("LocalObjectPath: %v", err)
		}
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected evicted file %s to be deleted, stat err=%v", p, err)
		}
	}
	for _, kept := range []struct {
		cat prodcap.StorageCategory
		sha string
	}{
		{prodcap.CategoryArtifacts, pinnedSHA},
		{prodcap.CategoryRecordings, unsyncedSHA},
		{prodcap.CategoryOfflineDB, newestSHA},
	} {
		p, err := mgr.LocalObjectPath(kept.cat, kept.sha)
		if err != nil {
			t.Fatalf("LocalObjectPath: %v", err)
		}
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("expected surviving file %s to remain, stat err=%v", p, err)
		}
	}

	// Verify browser_auth_profiles has 0 bytes deleted.
	gotAuth, err := os.ReadFile(authFile)
	if err != nil {
		t.Fatalf("auth profile file missing after eviction: %v", err)
	}
	if string(gotAuth) != string(authPayload) {
		t.Fatalf("auth profile file altered after eviction: got %q", string(gotAuth))
	}
}

func TestAC2_ClearCacheProtectsAuthProfilesAndPinned(t *testing.T) {
	mgr, _, authDir := openTestManager(t)
	ctx := ports.WithAccount(context.Background(), testAcmeAccountID)

	authFile := filepath.Join(authDir, "default-profile.json")
	authBytes := []byte(`{"cookies":"intact","session":"alive"}`)
	if err := os.WriteFile(authFile, authBytes, 0o600); err != nil {
		t.Fatalf("write auth profile: %v", err)
	}

	// Attempting to clear browser_auth_profiles must fail with ErrProtectedCategory.
	if _, err := mgr.ClearCache(ctx, testDeviceAcme1, []prodcap.StorageCategory{prodcap.ProtectedAuthProfilesCategory}); !errors.Is(err, prodcap.ErrProtectedCategory) {
		t.Fatalf("ClearCache(browser_auth_profiles) err = %v, want ErrProtectedCategory", err)
	}

	// Seed one object in each of the 6 managed categories + 1 pinned + 1 unsynced.
	pinnedSHA := shaOf("ac2-pinned")
	unsyncedSHA := shaOf("ac2-unsynced")
	var clearable []prodcap.StorageObject
	for i, cat := range prodcap.AllStorageCategories {
		obj := prodcap.StorageObject{
			DeviceID:    testDeviceAcme1,
			BlobSHA:     shaOf("ac2-cat-" + string(cat)),
			Category:    cat,
			Tier:        prodcap.StorageTierLocalCache,
			SizeBytes:   int64(100 * (i + 1)),
			Pinned:      false,
			CloudSynced: true,
		}
		if _, err := mgr.WriteLocalObject(ctx, obj, make([]byte, obj.SizeBytes)); err != nil {
			t.Fatalf("WriteLocalObject(%s): %v", cat, err)
		}
		clearable = append(clearable, obj)
	}
	if _, err := mgr.WriteLocalObject(ctx, prodcap.StorageObject{
		DeviceID:    testDeviceAcme1,
		BlobSHA:     pinnedSHA,
		Category:    prodcap.CategoryArtifacts,
		Tier:        prodcap.StorageTierLocalCache,
		SizeBytes:   400,
		Pinned:      true,
		CloudSynced: true,
	}, make([]byte, 400)); err != nil {
		t.Fatalf("WriteLocalObject pinned: %v", err)
	}
	if _, err := mgr.WriteLocalObject(ctx, prodcap.StorageObject{
		DeviceID:    testDeviceAcme1,
		BlobSHA:     unsyncedSHA,
		Category:    prodcap.CategorySkillVenvs,
		Tier:        prodcap.StorageTierLocalCache,
		SizeBytes:   300,
		Pinned:      false,
		CloudSynced: false,
	}, make([]byte, 300)); err != nil {
		t.Fatalf("WriteLocalObject unsynced: %v", err)
	}

	res, err := mgr.ClearCache(ctx, testDeviceAcme1, nil)
	if err != nil {
		t.Fatalf("ClearCache: %v", err)
	}
	if !res.ProtectedAuthProfilesKept {
		t.Fatalf("expected ProtectedAuthProfilesKept=true")
	}
	if res.EvictedCount != 6 || res.FreedBytes != 2100 || res.RemainingBytes != 700 {
		t.Fatalf("unexpected ClearCache result: %+v", res)
	}
	if res.SkippedPinned != 1 || res.SkippedUnsynced != 1 {
		t.Fatalf("expected SkippedPinned=1 SkippedUnsynced=1, got %+v", res)
	}

	// All 6 clearable files are removed.
	for _, obj := range clearable {
		p, _ := mgr.LocalObjectPath(obj.Category, obj.BlobSHA)
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected cleared file %s to be deleted", p)
		}
	}
	// Auth profiles directory retains 100% of bytes.
	gotAuth, err := os.ReadFile(authFile)
	if err != nil || string(gotAuth) != string(authBytes) {
		t.Fatalf("browser_auth_profiles modified by ClearCache: err=%v got=%q", err, string(gotAuth))
	}
}

func TestNewRejectsOverlappingAuthProfilesDir(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	sqlDB, err := sql.Open("sqlite", filepath.Join(tmp, "overlap.db"))
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()
	if err := storeprodcap.MigrateSQLite(ctx, sqlDB); err != nil {
		t.Fatalf("MigrateSQLite: %v", err)
	}
	st, err := storeprodcap.New(sqlDB, storeprodcap.DialectSQLite)
	if err != nil {
		t.Fatalf("storeprodcap.New: %v", err)
	}

	_, err = New(Config{
		Store:           st,
		CacheDir:        filepath.Join(tmp, "cache"),
		AuthProfilesDir: filepath.Join(tmp, "cache", ProtectedAuthProfilesDir),
	})
	if !errors.Is(err, prodcap.ErrProtectedCategory) {
		t.Fatalf("New with overlapping auth dir err = %v, want ErrProtectedCategory", err)
	}
}

func TestEnvConfigDefaultsAndParseByteSize(t *testing.T) {
	emptyEnv := func(string) (string, bool) { return "", false }
	if got := ResolveDefaultTier(emptyEnv, false); got != prodcap.StorageTierCloud {
		t.Fatalf("companion default tier = %q, want cloud", got)
	}
	if got := ResolveDefaultTier(emptyEnv, true); got != prodcap.StorageTierHost {
		t.Fatalf("host default tier = %q, want host", got)
	}
	if got := ResolveDefaultCapBytes(emptyEnv, false); got != DefaultCompanionCapBytes {
		t.Fatalf("companion default cap = %d, want %d", got, DefaultCompanionCapBytes)
	}
	if got := ResolveDefaultCapBytes(emptyEnv, true); got != DefaultHostCapBytes {
		t.Fatalf("host default cap = %d, want %d", got, DefaultHostCapBytes)
	}

	customEnv := func(k string) (string, bool) {
		switch k {
		case EnvDefaultTier:
			return "host", true
		case EnvCompanionCapBytes:
			return "1073741824", true
		case EnvHostCapBytes:
			return "21474836480", true
		default:
			return "", false
		}
	}
	if got := ResolveDefaultTier(customEnv, false); got != prodcap.StorageTierHost {
		t.Fatalf("override default tier = %q, want host", got)
	}
	if got := ResolveDefaultCapBytes(customEnv, false); got != 1073741824 {
		t.Fatalf("override companion cap = %d, want 1073741824", got)
	}
	if got := ResolveDefaultCapBytes(customEnv, true); got != 21474836480 {
		t.Fatalf("override host cap = %d, want 21474836480", got)
	}

	cases := []struct {
		in   string
		want int64
	}{
		{"2GB", DefaultCompanionCapBytes},
		{"2GiB", DefaultCompanionCapBytes},
		{"10GB", DefaultHostCapBytes},
		{"512MB", 512 * 1024 * 1024},
		{"2147483648", DefaultCompanionCapBytes},
		{"1.5GB", int64(1.5 * 1024 * 1024 * 1024)},
	}
	for _, tc := range cases {
		got, err := ParseByteSize(tc.in)
		if err != nil {
			t.Fatalf("ParseByteSize(%q) unexpected error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("ParseByteSize(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
	for _, bad := range []string{"", "0", "-5GB", "abc"} {
		if _, err := ParseByteSize(bad); err == nil {
			t.Fatalf("ParseByteSize(%q) expected error, got nil", bad)
		}
	}
}

func TestQuotaDaemonPeriodicEvictionAndShutdown(t *testing.T) {
	mgr, _, _ := openTestManager(t)
	ctx := ports.WithAccount(context.Background(), testAcmeAccountID)

	if err := mgr.SetCap(ctx, testDeviceAcme1, 100); err != nil {
		t.Fatalf("SetCap: %v", err)
	}
	if _, err := mgr.WriteLocalObject(ctx, prodcap.StorageObject{
		DeviceID:    testDeviceAcme1,
		BlobSHA:     shaOf("daemon-evict-me"),
		Category:    prodcap.CategoryLogsTemp,
		Tier:        prodcap.StorageTierLocalCache,
		SizeBytes:   250,
		Pinned:      false,
		CloudSynced: true,
	}, make([]byte, 250)); err != nil {
		t.Fatalf("WriteLocalObject: %v", err)
	}

	d, err := NewDaemon(DaemonConfig{
		Manager:  mgr,
		Interval: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewDaemon: %v", err)
	}
	d.Start(context.Background())

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		sum, err := mgr.Summary(ctx, testDeviceAcme1)
		if err != nil {
			t.Fatalf("Summary: %v", err)
		}
		if sum.LocalCacheBytes <= 100 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	sum, err := mgr.Summary(ctx, testDeviceAcme1)
	if err != nil {
		t.Fatalf("Summary: %v", err)
	}
	if sum.LocalCacheBytes != 0 {
		t.Fatalf("expected daemon to evict over-cap item, remaining local_cache_bytes=%d", sum.LocalCacheBytes)
	}

	stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := d.Close(stopCtx); err != nil {
		t.Fatalf("Daemon.Close: %v", err)
	}
}

func TestCrossTenantIsolationAndProtectAuthPolicyInvariant(t *testing.T) {
	mgr, _, _ := openTestManager(t)
	acmeCtx := ports.WithAccount(context.Background(), testAcmeAccountID)
	globexCtx := ports.WithAccount(context.Background(), testGlobexAccountID)

	// Disabling protect_auth_profiles must be rejected.
	disable := false
	if _, err := mgr.PutPolicy(acmeCtx, PolicyUpdate{
		DeviceID:            testDeviceAcme1,
		CacheCapBytes:       DefaultCompanionCapBytes,
		ProtectAuthProfiles: &disable,
	}); !errors.Is(err, prodcap.ErrProtectedCategory) {
		t.Fatalf("PutPolicy(protect=false) err = %v, want ErrProtectedCategory", err)
	}

	if _, err := mgr.PutPolicy(acmeCtx, PolicyUpdate{
		DeviceID:      testDeviceAcme1,
		DefaultTier:   prodcap.StorageTierCloud,
		CacheCapBytes: DefaultCompanionCapBytes,
	}); err != nil {
		t.Fatalf("PutPolicy: %v", err)
	}
	sha := shaOf("acme-secret-artifact")
	if _, err := mgr.TrackObject(acmeCtx, prodcap.StorageObject{
		DeviceID:    testDeviceAcme1,
		BlobSHA:     sha,
		Category:    prodcap.CategoryArtifacts,
		Tier:        prodcap.StorageTierLocalCache,
		SizeBytes:   1024,
		CloudSynced: true,
	}); err != nil {
		t.Fatalf("TrackObject: %v", err)
	}

	ownedByOther, err := mgr.DeviceOwnedByOtherTenant(globexCtx, testDeviceAcme1)
	if err != nil {
		t.Fatalf("DeviceOwnedByOtherTenant: %v", err)
	}
	if !ownedByOther {
		t.Fatalf("expected DeviceOwnedByOtherTenant=true for Globex probing Acme's device")
	}

	if err := mgr.Pin(globexCtx, testDeviceAcme1, sha); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant Pin err = %v, want ErrNotFound", err)
	}
	if _, err := mgr.FindObjectBySHA(globexCtx, testDeviceAcme1, sha); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant FindObjectBySHA err = %v, want ErrNotFound", err)
	}
	items, err := mgr.ListObjects(globexCtx, "", prodcap.ListObjectsFilter{})
	if err != nil {
		t.Fatalf("globex ListObjects: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("globex saw %d objects from acme", len(items))
	}
	if _, err := mgr.TrackObject(acmeCtx, prodcap.StorageObject{
		DeviceID: testDeviceAcme1,
		BlobSHA:  strings.Repeat("a", 64),
		Category: prodcap.ProtectedAuthProfilesCategory,
		Tier:     prodcap.StorageTierLocalCache,
	}); !errors.Is(err, prodcap.ErrProtectedCategory) {
		t.Fatalf("TrackObject(browser_auth_profiles) err = %v, want ErrProtectedCategory", err)
	}
}

func TestWriteLocalObject_ValidatesBeforeFilesystemMutation(t *testing.T) {
	mgr, cacheDir, _ := openTestManager(t)
	acmeCtx := ports.WithAccount(context.Background(), testAcmeAccountID)
	validSHA := shaOf("invalid-write-must-not-touch-disk")

	cases := []struct {
		name string
		ctx  context.Context
		obj  prodcap.StorageObject
		want error
	}{
		{
			name: "missing_account",
			ctx:  context.Background(),
			obj: prodcap.StorageObject{
				DeviceID: testDeviceAcme1,
				BlobSHA:  validSHA,
				Category: prodcap.CategoryArtifacts,
				Tier:     prodcap.StorageTierLocalCache,
			},
			want: ports.ErrMissingAccount,
		},
		{
			name: "invalid_device_id",
			ctx:  acmeCtx,
			obj: prodcap.StorageObject{
				DeviceID: "not-a-ulid",
				BlobSHA:  validSHA,
				Category: prodcap.CategoryArtifacts,
				Tier:     prodcap.StorageTierLocalCache,
			},
			want: ports.ErrInvalidInput,
		},
		{
			name: "invalid_tier",
			ctx:  acmeCtx,
			obj: prodcap.StorageObject{
				DeviceID: testDeviceAcme1,
				BlobSHA:  validSHA,
				Category: prodcap.CategoryArtifacts,
				Tier:     prodcap.StorageTier("invalid_tier"),
			},
			want: ports.ErrInvalidInput,
		},
		{
			name: "negative_size",
			ctx:  acmeCtx,
			obj: prodcap.StorageObject{
				DeviceID:  testDeviceAcme1,
				BlobSHA:   validSHA,
				Category:  prodcap.CategoryArtifacts,
				Tier:      prodcap.StorageTierLocalCache,
				SizeBytes: -1,
			},
			want: ports.ErrInvalidInput,
		},
		{
			name: "protected_category",
			ctx:  acmeCtx,
			obj: prodcap.StorageObject{
				DeviceID: testDeviceAcme1,
				BlobSHA:  validSHA,
				Category: prodcap.ProtectedAuthProfilesCategory,
				Tier:     prodcap.StorageTierLocalCache,
			},
			want: prodcap.ErrProtectedCategory,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := mgr.WriteLocalObject(tc.ctx, tc.obj, []byte("must-not-be-written")); !errors.Is(err, tc.want) {
				t.Fatalf("WriteLocalObject err = %v, want %v", err, tc.want)
			}
			p := filepath.Join(cacheDir, string(prodcap.CategoryArtifacts), validSHA)
			if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("expected no file written on validation error, stat err = %v", err)
			}
		})
	}
}

func TestWriteLocalObject_RollsBackFileOnDBFailure(t *testing.T) {
	mgr, cacheDir, _ := openTestManager(t)
	acmeCtx := ports.WithAccount(context.Background(), testAcmeAccountID)

	// Seed one existing file before closing the DB so we verify overwrite rollback too.
	existingSHA := shaOf("existing-before-db-failure")
	if _, err := mgr.WriteLocalObject(acmeCtx, prodcap.StorageObject{
		DeviceID:    testDeviceAcme1,
		BlobSHA:     existingSHA,
		Category:    prodcap.CategoryArtifacts,
		Tier:        prodcap.StorageTierLocalCache,
		CloudSynced: true,
	}, []byte("original-payload")); err != nil {
		t.Fatalf("seed WriteLocalObject: %v", err)
	}

	// Close the underlying SQLite handle to force TrackObject persistence to fail.
	sqlDB, err := mgr.Store().DB().DB()
	if err != nil {
		t.Fatalf("mgr.Store().DB().DB(): %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("sqlDB.Close: %v", err)
	}

	// 1. New object write fails DB persistence -> confined file must be removed (no orphan).
	newSHA := shaOf("orphan-must-be-cleaned-up")
	if _, err := mgr.WriteLocalObject(acmeCtx, prodcap.StorageObject{
		DeviceID:    testDeviceAcme1,
		BlobSHA:     newSHA,
		Category:    prodcap.CategoryArtifacts,
		Tier:        prodcap.StorageTierLocalCache,
		CloudSynced: true,
	}, []byte("new-payload")); err == nil {
		t.Fatalf("expected DB failure error, got nil")
	}
	newPath := filepath.Join(cacheDir, string(prodcap.CategoryArtifacts), newSHA)
	if _, err := os.Stat(newPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected orphan file %s to be removed after DB failure, stat err = %v", newPath, err)
	}

	// 2. Overwrite of existing object fails DB persistence -> original bytes must be restored.
	if _, err := mgr.WriteLocalObject(acmeCtx, prodcap.StorageObject{
		DeviceID:    testDeviceAcme1,
		BlobSHA:     existingSHA,
		Category:    prodcap.CategoryArtifacts,
		Tier:        prodcap.StorageTierLocalCache,
		CloudSynced: true,
	}, []byte("corrupted-partial-overwrite")); err == nil {
		t.Fatalf("expected DB failure error on overwrite, got nil")
	}
	existingPath := filepath.Join(cacheDir, string(prodcap.CategoryArtifacts), existingSHA)
	got, err := os.ReadFile(existingPath)
	if err != nil || string(got) != "original-payload" {
		t.Fatalf("expected original file payload restored after DB failure, got %q (err=%v)", string(got), err)
	}
}

func TestWriteLocalObject_ConcurrentWithEvictionAndClearRace(t *testing.T) {
	mgr, cacheDir, _ := openTestManager(t)
	acmeCtx := ports.WithAccount(context.Background(), testAcmeAccountID)

	if _, err := mgr.PutPolicy(acmeCtx, PolicyUpdate{
		DeviceID:      testDeviceAcme1,
		DefaultTier:   prodcap.StorageTierCloud,
		CacheCapBytes: 256,
	}); err != nil {
		t.Fatalf("PutPolicy: %v", err)
	}

	var wg sync.WaitGroup
	errCh := make(chan error, 64)

	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 6; i++ {
				sha := shaOf(fmt.Sprintf("race-obj-%d-%d", worker, i))
				if _, err := mgr.WriteLocalObject(acmeCtx, prodcap.StorageObject{
					DeviceID:    testDeviceAcme1,
					BlobSHA:     sha,
					Category:    prodcap.CategoryArtifacts,
					Tier:        prodcap.StorageTierLocalCache,
					SizeBytes:   64,
					CloudSynced: true,
				}, make([]byte, 64)); err != nil {
					errCh <- fmt.Errorf("WriteLocalObject(%d,%d): %w", worker, i, err)
					return
				}
			}
		}(g)
	}

	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 6; i++ {
				if _, err := mgr.RunEviction(acmeCtx, testDeviceAcme1); err != nil {
					errCh <- fmt.Errorf("RunEviction: %w", err)
					return
				}
			}
		}()
	}

	for g := 0; g < 2; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 4; i++ {
				if _, err := mgr.ClearCache(acmeCtx, testDeviceAcme1, nil); err != nil {
					errCh <- fmt.Errorf("ClearCache: %w", err)
					return
				}
			}
		}()
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}

	// Verify final disk vs DB consistency: every local_cache DB row exists on disk,
	// and every on-disk file in artifacts corresponds to a tracked local_cache row.
	objs, err := mgr.ListObjects(acmeCtx, testDeviceAcme1, prodcap.ListObjectsFilter{Tier: prodcap.StorageTierLocalCache})
	if err != nil {
		t.Fatalf("ListObjects: %v", err)
	}
	tracked := make(map[string]struct{}, len(objs))
	for _, o := range objs {
		tracked[o.BlobSHA] = struct{}{}
		p := filepath.Join(cacheDir, string(o.Category), o.BlobSHA)
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("tracked local_cache object %s missing on disk: %v", o.BlobSHA, err)
		}
	}
	entries, err := os.ReadDir(filepath.Join(cacheDir, string(prodcap.CategoryArtifacts)))
	if err != nil {
		t.Fatalf("ReadDir artifacts: %v", err)
	}
	for _, ent := range entries {
		if _, ok := tracked[ent.Name()]; !ok {
			t.Fatalf("orphan file %s left on disk without local_cache DB row", ent.Name())
		}
	}
}

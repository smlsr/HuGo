package manager

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	storeprodcap "github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

// Config configures a local or cloud-backed CacheManager instance.
type Config struct {
	// Store provides durable SQLite or PostgreSQL storage_policies and
	// storage_object_tiers repositories. Required.
	Store *storeprodcap.Store

	// CacheDir is the optional local filesystem root holding the six managed
	// cache category directories (<CacheDir>/<category>/<sha>). When empty,
	// Manager operates in metadata-only mode (e.g., hugo-cloud control plane).
	CacheDir string

	// AuthProfilesDir is the optional local filesystem directory holding
	// protected browser authentication profiles. It must never overlap CacheDir
	// and is never modified or deleted by eviction or ClearCache.
	AuthProfilesDir string

	// IsHost selects the default storage tier ("host") and default cache cap
	// (10 GiB) for Desktop hosts; false selects companion defaults ("cloud", 2 GiB).
	IsHost bool

	// DefaultTier optionally overrides ResolveDefaultTier when set.
	DefaultTier prodcap.StorageTier

	// DefaultCapBytes optionally overrides ResolveDefaultCapBytes when > 0.
	DefaultCapBytes int64

	// LookupEnv optionally overrides os.LookupEnv for testing env defaults.
	LookupEnv func(string) (string, bool)

	// Bus optionally receives storage lifecycle events (storage.cache.evicted,
	// storage.cache.cleared, storage.policy.updated).
	Bus ports.Bus

	// Clock optionally supplies the current UTC time.
	Clock func() time.Time

	// Logger optionally overrides slog.Default().
	Logger *slog.Logger
}

// Manager implements prodcap.CacheManager backed by storeprodcap.Store and
// optional confined local disk cache directories.
type Manager struct {
	store           *storeprodcap.Store
	policies        *storeprodcap.StoragePolicyRepo
	tiers           *storeprodcap.StorageObjectTierRepo
	cacheDir        string
	authProfilesDir string
	defaultTier     prodcap.StorageTier
	defaultCapBytes int64
	bus             ports.Bus
	clock           func() time.Time
	logger          *slog.Logger

	mu sync.Mutex
}

var _ prodcap.CacheManager = (*Manager)(nil)

// New constructs a validated Manager. When both CacheDir and AuthProfilesDir
// are supplied, New verifies they do not overlap so browser_auth_profiles is
// physically isolated from local cache directories.
func New(cfg Config) (*Manager, error) {
	if cfg.Store == nil {
		return nil, fmt.Errorf("cache manager: store is required")
	}

	var cleanCacheDir, cleanAuthDir string
	if strings.TrimSpace(cfg.CacheDir) != "" {
		abs, err := filepath.Abs(strings.TrimSpace(cfg.CacheDir))
		if err != nil {
			return nil, fmt.Errorf("cache manager: resolve cache_dir: %w", err)
		}
		cleanCacheDir = filepath.Clean(abs)
	}
	if strings.TrimSpace(cfg.AuthProfilesDir) != "" {
		abs, err := filepath.Abs(strings.TrimSpace(cfg.AuthProfilesDir))
		if err != nil {
			return nil, fmt.Errorf("cache manager: resolve auth_profiles_dir: %w", err)
		}
		cleanAuthDir = filepath.Clean(abs)
	}
	if cleanCacheDir != "" && cleanAuthDir != "" {
		if pathsOverlap(cleanCacheDir, cleanAuthDir) {
			return nil, fmt.Errorf("%w: cache_dir %q must not overlap protected auth_profiles_dir %q",
				prodcap.ErrProtectedCategory, cleanCacheDir, cleanAuthDir)
		}
	}

	defTier := cfg.DefaultTier
	if !defTier.ValidDefault() {
		defTier = ResolveDefaultTier(cfg.LookupEnv, cfg.IsHost)
	}
	defCap := cfg.DefaultCapBytes
	if defCap <= 0 {
		defCap = ResolveDefaultCapBytes(cfg.LookupEnv, cfg.IsHost)
	}
	clock := cfg.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}

	return &Manager{
		store:           cfg.Store,
		policies:        cfg.Store.StoragePolicies(),
		tiers:           cfg.Store.StorageObjectTiers(),
		cacheDir:        cleanCacheDir,
		authProfilesDir: cleanAuthDir,
		defaultTier:     defTier,
		defaultCapBytes: defCap,
		bus:             cfg.Bus,
		clock:           clock,
		logger:          logger,
	}, nil
}

// Store returns the underlying prodcap Store.
func (m *Manager) Store() *storeprodcap.Store { return m.store }

// DefaultTier returns the manager's configured default write storage tier.
func (m *Manager) DefaultTier() prodcap.StorageTier { return m.defaultTier }

// DefaultCapBytes returns the manager's configured default cache cap in bytes.
func (m *Manager) DefaultCapBytes() int64 { return m.defaultCapBytes }

// CacheDir returns the absolute managed cache directory root (empty in metadata-only mode).
func (m *Manager) CacheDir() string { return m.cacheDir }

// AuthProfilesDir returns the protected browser_auth_profiles directory path.
func (m *Manager) AuthProfilesDir() string { return m.authProfilesDir }

// EnsureLayout creates the six managed cache category directories under
// CacheDir (if configured) and the isolated AuthProfilesDir (if configured).
func (m *Manager) EnsureLayout() error {
	if m.cacheDir != "" {
		for _, cat := range prodcap.AllStorageCategories {
			if err := os.MkdirAll(filepath.Join(m.cacheDir, string(cat)), 0o700); err != nil {
				return fmt.Errorf("cache manager: mkdir category %s: %w", cat, err)
			}
		}
	}
	if m.authProfilesDir != "" {
		if err := os.MkdirAll(m.authProfilesDir, 0o700); err != nil {
			return fmt.Errorf("cache manager: mkdir auth_profiles_dir: %w", err)
		}
	}
	return nil
}

// PolicyUpdate specifies fields for creating or updating a device storage policy.
type PolicyUpdate struct {
	DeviceID            string
	DefaultTier         prodcap.StorageTier
	CacheCapBytes       int64
	EvictionPolicy      string
	ProtectAuthProfiles *bool
}

// GetPolicy retrieves the persisted StoragePolicy for deviceID in the caller's
// tenant, or synthesizes the default policy if none has been persisted yet.
func (m *Manager) GetPolicy(ctx context.Context, deviceID string) (storeprodcap.StoragePolicy, bool, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return storeprodcap.StoragePolicy{}, false, err
	}
	deviceID = strings.TrimSpace(deviceID)
	if len(deviceID) != 26 {
		return storeprodcap.StoragePolicy{}, false, fmt.Errorf("%w: device_id must be a 26-character ULID", ports.ErrInvalidInput)
	}
	pol, err := m.policies.GetByDevice(ctx, deviceID)
	if err == nil {
		// Enforce invariant: browser_auth_profiles protection is always true.
		pol.ProtectAuthProfiles = true
		return pol, true, nil
	}
	if !errors.Is(err, ports.ErrNotFound) {
		return storeprodcap.StoragePolicy{}, false, err
	}
	return storeprodcap.StoragePolicy{
		AccountID:           acct,
		DeviceID:            deviceID,
		DefaultTier:         string(m.defaultTier),
		CacheCapBytes:       m.defaultCapBytes,
		EvictionPolicy:      DefaultEvictionPolicy,
		ProtectAuthProfiles: true,
		UpdatedAt:           m.clock().UTC(),
	}, false, nil
}

// PutPolicy upserts the tenant-scoped storage policy for a device.
// Disabling protect_auth_profiles is strictly refused with prodcap.ErrProtectedCategory.
func (m *Manager) PutPolicy(ctx context.Context, upd PolicyUpdate) (storeprodcap.StoragePolicy, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return storeprodcap.StoragePolicy{}, err
	}
	deviceID := strings.TrimSpace(upd.DeviceID)
	if len(deviceID) != 26 {
		return storeprodcap.StoragePolicy{}, fmt.Errorf("%w: device_id must be a 26-character ULID", ports.ErrInvalidInput)
	}
	if upd.CacheCapBytes <= 0 {
		return storeprodcap.StoragePolicy{}, fmt.Errorf("%w: cache_cap_bytes must be > 0", ports.ErrInvalidInput)
	}
	if upd.ProtectAuthProfiles != nil && !*upd.ProtectAuthProfiles {
		return storeprodcap.StoragePolicy{}, fmt.Errorf("%w: protect_auth_profiles cannot be disabled", prodcap.ErrProtectedCategory)
	}
	evictionPolicy := strings.TrimSpace(upd.EvictionPolicy)
	if evictionPolicy == "" {
		evictionPolicy = DefaultEvictionPolicy
	}
	if evictionPolicy != DefaultEvictionPolicy {
		return storeprodcap.StoragePolicy{}, fmt.Errorf("%w: unsupported eviction_policy %q", ports.ErrInvalidInput, evictionPolicy)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	var saved storeprodcap.StoragePolicy
	err = m.store.InTx(ctx, func(txCtx context.Context) error {
		existing, getErr := m.policies.GetByDevice(txCtx, deviceID)
		if getErr != nil && !errors.Is(getErr, ports.ErrNotFound) {
			return getErr
		}

		tier := upd.DefaultTier
		if tier == "" {
			if getErr == nil && prodcap.StorageTier(existing.DefaultTier).ValidDefault() {
				tier = prodcap.StorageTier(existing.DefaultTier)
			} else {
				tier = m.defaultTier
			}
		}
		if !tier.ValidDefault() {
			return fmt.Errorf("%w: invalid default_tier %q", ports.ErrInvalidInput, tier)
		}

		id := storeprodcap.NewULID()
		if getErr == nil && existing.ID != "" {
			id = existing.ID
		}
		saved = storeprodcap.StoragePolicy{
			ID:                  id,
			AccountID:           acct,
			DeviceID:            deviceID,
			DefaultTier:         string(tier),
			CacheCapBytes:       upd.CacheCapBytes,
			EvictionPolicy:      evictionPolicy,
			ProtectAuthProfiles: true,
			UpdatedAt:           m.clock().UTC(),
		}
		return m.policies.Put(txCtx, saved)
	})
	if err != nil {
		return storeprodcap.StoragePolicy{}, err
	}

	m.logger.InfoContext(ctx, "storage policy updated",
		"event", LogEvent,
		"op", EventPolicyUpdated,
		"account_id", acct,
		"device_id", deviceID,
		"default_tier", saved.DefaultTier,
		"cache_cap_bytes", saved.CacheCapBytes,
	)
	m.emitEvent(ctx, acct, EventPolicyUpdated, map[string]any{
		"device_id":             deviceID,
		"default_tier":          saved.DefaultTier,
		"cache_cap_bytes":       saved.CacheCapBytes,
		"eviction_policy":       saved.EvictionPolicy,
		"protect_auth_profiles": saved.ProtectAuthProfiles,
	})
	return saved, nil
}

// ListPolicies returns all storage policies for the caller's tenant.
func (m *Manager) ListPolicies(ctx context.Context) ([]storeprodcap.StoragePolicy, error) {
	if _, err := ports.RequireAccount(ctx); err != nil {
		return nil, err
	}
	var all []storeprodcap.StoragePolicy
	var cursor string
	for {
		page, err := m.policies.List(ctx, ports.ListOpts{Limit: 200, Cursor: cursor})
		if err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	return all, nil
}

func (m *Manager) validateTrackObject(ctx context.Context, obj prodcap.StorageObject) (acct, sha, deviceID string, err error) {
	acct, err = ports.RequireAccount(ctx)
	if err != nil {
		return "", "", "", err
	}
	if err := ValidateCategory(obj.Category); err != nil {
		if errors.Is(err, prodcap.ErrProtectedCategory) {
			return "", "", "", err
		}
		return "", "", "", fmt.Errorf("%w: %v", ports.ErrInvalidInput, err)
	}
	if !obj.Tier.Valid() {
		return "", "", "", fmt.Errorf("%w: invalid storage tier %q", ports.ErrInvalidInput, obj.Tier)
	}
	deviceID = strings.TrimSpace(obj.DeviceID)
	if len(deviceID) != 26 {
		return "", "", "", fmt.Errorf("%w: device_id must be a 26-character ULID", ports.ErrInvalidInput)
	}
	sha = strings.ToLower(strings.TrimSpace(obj.BlobSHA))
	if !isHexSHA256(sha) {
		return "", "", "", fmt.Errorf("%w: blob_sha must be 64 lowercase hex characters", ports.ErrInvalidInput)
	}
	if obj.SizeBytes < 0 {
		return "", "", "", fmt.Errorf("%w: size_bytes must be >= 0", ports.ErrInvalidInput)
	}
	return acct, sha, deviceID, nil
}

// TrackObject records or updates a tiered storage object in storage_object_tiers.
// It rejects browser_auth_profiles with prodcap.ErrProtectedCategory.
func (m *Manager) TrackObject(ctx context.Context, obj prodcap.StorageObject) (prodcap.StorageObject, error) {
	acct, sha, deviceID, err := m.validateTrackObject(ctx, obj)
	if err != nil {
		return prodcap.StorageObject{}, err
	}
	obj.DeviceID = deviceID

	m.mu.Lock()
	defer m.mu.Unlock()
	return m.trackObjectLocked(ctx, acct, sha, obj)
}

func (m *Manager) trackObjectLocked(ctx context.Context, acct, sha string, obj prodcap.StorageObject) (prodcap.StorageObject, error) {
	var row storeprodcap.StorageObjectTier
	err := m.store.InTx(ctx, func(txCtx context.Context) error {
		id := strings.TrimSpace(obj.ID)
		if id == "" {
			// Check for existing row by (device_id, blob_sha, category) to upsert cleanly.
			page, listErr := m.tiers.List(txCtx, ports.ListOpts{
				Limit: 10,
				Filter: map[string]string{
					"device_id": obj.DeviceID,
					"blob_sha":  sha,
					"category":  string(obj.Category),
				},
			})
			if listErr != nil {
				return listErr
			}
			if len(page.Items) > 0 {
				id = page.Items[0].ID
			} else {
				id = storeprodcap.NewULID()
			}
		}
		accessed := obj.LastAccessedAt
		if accessed.IsZero() {
			accessed = m.clock().UTC()
		} else {
			accessed = accessed.UTC()
		}
		row = storeprodcap.StorageObjectTier{
			ID:             id,
			AccountID:      acct,
			DeviceID:       obj.DeviceID,
			BlobSHA:        sha,
			Category:       string(obj.Category),
			Tier:           string(obj.Tier),
			SizeBytes:      obj.SizeBytes,
			Pinned:         obj.Pinned,
			CloudSynced:    obj.CloudSynced,
			LastAccessedAt: accessed,
		}
		return m.tiers.Put(txCtx, row)
	})
	if err != nil {
		return prodcap.StorageObject{}, err
	}
	return toPortObject(row), nil
}

// WriteLocalObject writes payload bytes into the confined local cache category
// directory (<CacheDir>/<category>/<sha>) and records metadata in storage_object_tiers.
// Validation runs before any filesystem mutation, m.mu is held across disk and
// DB persistence so concurrent eviction/clear passes cannot race, and any newly
// written file is removed if DB persistence fails.
func (m *Manager) WriteLocalObject(ctx context.Context, obj prodcap.StorageObject, data []byte) (prodcap.StorageObject, error) {
	if m.cacheDir == "" {
		return prodcap.StorageObject{}, fmt.Errorf("%w: local cache_dir is not configured", ports.ErrInvalidInput)
	}
	if obj.SizeBytes == 0 {
		obj.SizeBytes = int64(len(data))
	}
	if obj.Tier == "" {
		obj.Tier = prodcap.StorageTierLocalCache
	}
	acct, sha, deviceID, err := m.validateTrackObject(ctx, obj)
	if err != nil {
		return prodcap.StorageObject{}, err
	}
	obj.DeviceID = deviceID

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.EnsureLayout(); err != nil {
		return prodcap.StorageObject{}, err
	}
	targetPath := filepath.Join(m.cacheDir, string(obj.Category), sha)
	prevData, prevErr := os.ReadFile(targetPath)
	existed := prevErr == nil

	if err := m.writeConfinedFile(obj.Category, sha, data); err != nil {
		return prodcap.StorageObject{}, err
	}
	tracked, err := m.trackObjectLocked(ctx, acct, sha, obj)
	if err != nil {
		if existed {
			_ = m.writeConfinedFile(obj.Category, sha, prevData)
		} else {
			m.removeConfinedFile(obj.Category, sha)
		}
		return prodcap.StorageObject{}, err
	}
	return tracked, nil
}

// LocalObjectPath returns the expected on-disk path for a managed cache object.
// Returns an error for invalid categories (including browser_auth_profiles) or invalid SHAs.
func (m *Manager) LocalObjectPath(category prodcap.StorageCategory, sha string) (string, error) {
	if m.cacheDir == "" {
		return "", fmt.Errorf("%w: local cache_dir is not configured", ports.ErrInvalidInput)
	}
	if err := ValidateCategory(category); err != nil {
		if errors.Is(err, prodcap.ErrProtectedCategory) {
			return "", err
		}
		return "", fmt.Errorf("%w: %v", ports.ErrInvalidInput, err)
	}
	sha = strings.ToLower(strings.TrimSpace(sha))
	if !isHexSHA256(sha) {
		return "", fmt.Errorf("%w: blob_sha must be 64 lowercase hex characters", ports.ErrInvalidInput)
	}
	return filepath.Join(m.cacheDir, string(category), sha), nil
}

// Summary implements prodcap.CacheManager.Summary.
func (m *Manager) Summary(ctx context.Context, deviceID string) (prodcap.CacheSummary, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return prodcap.CacheSummary{}, err
	}
	pol, _, err := m.GetPolicy(ctx, deviceID)
	if err != nil {
		return prodcap.CacheSummary{}, err
	}
	rows, err := m.listAllObjects(ctx, map[string]string{"device_id": deviceID})
	if err != nil {
		return prodcap.CacheSummary{}, err
	}

	byCat := make(map[prodcap.StorageCategory]*prodcap.StorageCategoryUsage, len(prodcap.AllStorageCategories))
	for _, cat := range prodcap.AllStorageCategories {
		byCat[cat] = &prodcap.StorageCategoryUsage{Category: cat}
	}

	out := prodcap.CacheSummary{
		AccountID:           acct,
		DeviceID:            deviceID,
		DefaultTier:         prodcap.StorageTier(pol.DefaultTier),
		CacheCapBytes:       pol.CacheCapBytes,
		ProtectAuthProfiles: true,
		UpdatedAt:           pol.UpdatedAt.UTC(),
	}
	for _, r := range rows {
		out.TotalBytes += r.SizeBytes
		if prodcap.StorageTier(r.Tier) == prodcap.StorageTierLocalCache {
			out.LocalCacheBytes += r.SizeBytes
		}
		if r.Pinned {
			out.PinnedBytes += r.SizeBytes
		}
		evictable := prodcap.StorageTier(r.Tier) == prodcap.StorageTierLocalCache && !r.Pinned && r.CloudSynced
		if evictable {
			out.EvictableBytes += r.SizeBytes
		}
		if u, ok := byCat[prodcap.StorageCategory(r.Category)]; ok {
			u.ObjectCount++
			u.TotalBytes += r.SizeBytes
			if r.Pinned {
				u.PinnedBytes += r.SizeBytes
			}
			if evictable {
				u.EvictableBytes += r.SizeBytes
			}
		}
	}
	out.Categories = make([]prodcap.StorageCategoryUsage, 0, len(prodcap.AllStorageCategories))
	for _, cat := range prodcap.AllStorageCategories {
		out.Categories = append(out.Categories, *byCat[cat])
	}
	return out, nil
}

// ListObjects implements prodcap.CacheManager.ListObjects.
func (m *Manager) ListObjects(ctx context.Context, deviceID string, filter prodcap.ListObjectsFilter) ([]prodcap.StorageObject, error) {
	page, err := m.ListObjectsPage(ctx, deviceID, filter, "")
	if err != nil {
		return nil, err
	}
	return page.Items, nil
}

// ListObjectsPage lists tenant-scoped storage objects with cursor pagination.
func (m *Manager) ListObjectsPage(ctx context.Context, deviceID string, filter prodcap.ListObjectsFilter, cursor string) (ports.Page[prodcap.StorageObject], error) {
	if _, err := ports.RequireAccount(ctx); err != nil {
		return ports.Page[prodcap.StorageObject]{}, err
	}
	if filter.Category != "" {
		if err := ValidateCategory(filter.Category); err != nil {
			if errors.Is(err, prodcap.ErrProtectedCategory) {
				return ports.Page[prodcap.StorageObject]{}, err
			}
			return ports.Page[prodcap.StorageObject]{}, fmt.Errorf("%w: %v", ports.ErrInvalidInput, err)
		}
	}
	if filter.Tier != "" && !filter.Tier.Valid() {
		return ports.Page[prodcap.StorageObject]{}, fmt.Errorf("%w: invalid storage tier %q", ports.ErrInvalidInput, filter.Tier)
	}
	deviceID = strings.TrimSpace(deviceID)
	if deviceID != "" && len(deviceID) != 26 {
		return ports.Page[prodcap.StorageObject]{}, fmt.Errorf("%w: device_id must be a 26-character ULID", ports.ErrInvalidInput)
	}

	repoFilter := make(map[string]string)
	if deviceID != "" {
		repoFilter["device_id"] = deviceID
	}
	if filter.Category != "" {
		repoFilter["category"] = string(filter.Category)
	}
	if filter.Tier != "" {
		repoFilter["tier"] = string(filter.Tier)
	}

	rows, err := m.listAllObjects(ctx, repoFilter)
	if err != nil {
		return ports.Page[prodcap.StorageObject]{}, err
	}

	filtered := make([]prodcap.StorageObject, 0, len(rows))
	for _, r := range rows {
		if filter.PinnedOnly != nil && r.Pinned != *filter.PinnedOnly {
			continue
		}
		filtered = append(filtered, toPortObject(r))
	}
	// Deterministic order: most recently accessed first, tie-break by ID ascending.
	sort.Slice(filtered, func(i, j int) bool {
		if !filtered[i].LastAccessedAt.Equal(filtered[j].LastAccessedAt) {
			return filtered[i].LastAccessedAt.After(filtered[j].LastAccessedAt)
		}
		return filtered[i].ID < filtered[j].ID
	})

	start := 0
	if cursor != "" {
		found := false
		for i, item := range filtered {
			if item.ID == cursor {
				start = i + 1
				found = true
				break
			}
		}
		if !found {
			return ports.Page[prodcap.StorageObject]{}, fmt.Errorf("%w: invalid cursor", ports.ErrInvalidInput)
		}
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	if start >= len(filtered) {
		return ports.Page[prodcap.StorageObject]{Items: []prodcap.StorageObject{}}, nil
	}
	end := start + limit
	var nextCursor string
	if end < len(filtered) {
		nextCursor = filtered[end-1].ID
	} else {
		end = len(filtered)
	}
	return ports.Page[prodcap.StorageObject]{
		Items:      filtered[start:end],
		NextCursor: nextCursor,
	}, nil
}

// Pin implements prodcap.CacheManager.Pin.
func (m *Manager) Pin(ctx context.Context, deviceID, blobSHA string) error {
	return m.setPinned(ctx, deviceID, blobSHA, true)
}

// Unpin implements prodcap.CacheManager.Unpin.
func (m *Manager) Unpin(ctx context.Context, deviceID, blobSHA string) error {
	return m.setPinned(ctx, deviceID, blobSHA, false)
}

func (m *Manager) setPinned(ctx context.Context, deviceID, blobSHA string, pinned bool) error {
	if _, err := ports.RequireAccount(ctx); err != nil {
		return err
	}
	sha := strings.ToLower(strings.TrimSpace(blobSHA))
	if sha == "" {
		return fmt.Errorf("%w: blob_sha is required", ports.ErrInvalidInput)
	}
	return m.tiers.SetPinned(ctx, strings.TrimSpace(deviceID), sha, pinned)
}

// SetCap implements prodcap.CacheManager.SetCap.
func (m *Manager) SetCap(ctx context.Context, deviceID string, capBytes int64) error {
	_, err := m.PutPolicy(ctx, PolicyUpdate{
		DeviceID:      deviceID,
		CacheCapBytes: capBytes,
	})
	return err
}

// ClearCache implements prodcap.CacheManager.ClearCache.
// It strictly refuses prodcap.ProtectedAuthProfilesCategory ("browser_auth_profiles")
// and never deletes pinned items, unsynced items, or any files in AuthProfilesDir.
func (m *Manager) ClearCache(ctx context.Context, deviceID string, categories []prodcap.StorageCategory) (prodcap.EvictionResult, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return prodcap.EvictionResult{}, err
	}
	deviceID = strings.TrimSpace(deviceID)
	if len(deviceID) != 26 {
		return prodcap.EvictionResult{}, fmt.Errorf("%w: device_id must be a 26-character ULID", ports.ErrInvalidInput)
	}

	targetCats := make(map[prodcap.StorageCategory]bool, len(prodcap.AllStorageCategories))
	if len(categories) == 0 {
		for _, c := range prodcap.AllStorageCategories {
			targetCats[c] = true
		}
	} else {
		for _, c := range categories {
			if err := ValidateCategory(c); err != nil {
				if errors.Is(err, prodcap.ErrProtectedCategory) {
					return prodcap.EvictionResult{}, err
				}
				return prodcap.EvictionResult{}, fmt.Errorf("%w: %v", ports.ErrInvalidInput, err)
			}
			targetCats[prodcap.StorageCategory(strings.TrimSpace(string(c)))] = true
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	res := prodcap.EvictionResult{
		DeviceID:                  deviceID,
		ProtectedAuthProfilesKept: true,
	}
	var toRemoveFiles []storeprodcap.StorageObjectTier

	err = m.store.InTx(ctx, func(txCtx context.Context) error {
		rows, listErr := m.listAllObjects(txCtx, map[string]string{"device_id": deviceID})
		if listErr != nil {
			return listErr
		}
		for _, r := range rows {
			if prodcap.StorageTier(r.Tier) != prodcap.StorageTierLocalCache {
				continue
			}
			cat := prodcap.StorageCategory(r.Category)
			if !targetCats[cat] {
				res.RemainingBytes += r.SizeBytes
				continue
			}
			if r.Pinned {
				res.SkippedPinned++
				res.RemainingBytes += r.SizeBytes
				continue
			}
			if !r.CloudSynced {
				res.SkippedUnsynced++
				res.RemainingBytes += r.SizeBytes
				continue
			}
			if delErr := m.tiers.Delete(txCtx, r.ID); delErr != nil {
				return delErr
			}
			toRemoveFiles = append(toRemoveFiles, r)
			res.EvictedCount++
			res.FreedBytes += r.SizeBytes
		}
		return nil
	})
	if err != nil {
		return prodcap.EvictionResult{}, err
	}

	// Remove on-disk local cache files ONLY for evicted rows in validated categories.
	// AuthProfilesDir is never opened, walked, or touched.
	for _, r := range toRemoveFiles {
		m.removeConfinedFile(prodcap.StorageCategory(r.Category), r.BlobSHA)
	}

	m.logger.InfoContext(ctx, "local cache cleared",
		"event", LogEvent,
		"op", EventCacheCleared,
		"account_id", acct,
		"device_id", deviceID,
		"evicted_count", res.EvictedCount,
		"freed_bytes", res.FreedBytes,
		"remaining_bytes", res.RemainingBytes,
		"skipped_pinned", res.SkippedPinned,
		"skipped_unsynced", res.SkippedUnsynced,
		"protected_auth_profiles_kept", true,
	)
	m.emitEvent(ctx, acct, EventCacheCleared, map[string]any{
		"device_id":                    deviceID,
		"evicted_count":                res.EvictedCount,
		"freed_bytes":                  res.FreedBytes,
		"remaining_bytes":              res.RemainingBytes,
		"skipped_pinned":               res.SkippedPinned,
		"skipped_unsynced":             res.SkippedUnsynced,
		"protected_auth_profiles_kept": true,
	})
	return res, nil
}

// RunEviction implements prodcap.CacheManager.RunEviction.
// When local_cache usage exceeds cache_cap_bytes, it evicts the oldest
// (least-recently-accessed) unpinned, cloud_synced=true local_cache objects
// until usage is at or below cap, strictly skipping pinned items, unsynced
// items, and browser_auth_profiles.
func (m *Manager) RunEviction(ctx context.Context, deviceID string) (prodcap.EvictionResult, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return prodcap.EvictionResult{}, err
	}
	deviceID = strings.TrimSpace(deviceID)
	if len(deviceID) != 26 {
		return prodcap.EvictionResult{}, fmt.Errorf("%w: device_id must be a 26-character ULID", ports.ErrInvalidInput)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	res := prodcap.EvictionResult{
		DeviceID:                  deviceID,
		ProtectedAuthProfilesKept: true,
	}
	var toRemoveFiles []storeprodcap.StorageObjectTier

	err = m.store.InTx(ctx, func(txCtx context.Context) error {
		pol, _, polErr := m.GetPolicy(txCtx, deviceID)
		if polErr != nil {
			return polErr
		}
		rows, listErr := m.listAllObjects(txCtx, map[string]string{"device_id": deviceID})
		if listErr != nil {
			return listErr
		}

		var localBytes int64
		var candidates []storeprodcap.StorageObjectTier
		for _, r := range rows {
			if prodcap.StorageTier(r.Tier) != prodcap.StorageTierLocalCache {
				continue
			}
			localBytes += r.SizeBytes
			if r.Pinned {
				res.SkippedPinned++
				continue
			}
			if !r.CloudSynced {
				res.SkippedUnsynced++
				continue
			}
			// Never evict anything outside the 6 managed categories.
			if !prodcap.StorageCategory(r.Category).Valid() {
				continue
			}
			candidates = append(candidates, r)
		}

		// LRU order: oldest last_accessed_at first, deterministic tie-breakers.
		sort.Slice(candidates, func(i, j int) bool {
			if !candidates[i].LastAccessedAt.Equal(candidates[j].LastAccessedAt) {
				return candidates[i].LastAccessedAt.Before(candidates[j].LastAccessedAt)
			}
			if candidates[i].BlobSHA != candidates[j].BlobSHA {
				return candidates[i].BlobSHA < candidates[j].BlobSHA
			}
			return candidates[i].ID < candidates[j].ID
		})

		for _, cand := range candidates {
			if localBytes <= pol.CacheCapBytes {
				break
			}
			if delErr := m.tiers.Delete(txCtx, cand.ID); delErr != nil {
				return delErr
			}
			toRemoveFiles = append(toRemoveFiles, cand)
			localBytes -= cand.SizeBytes
			res.EvictedCount++
			res.FreedBytes += cand.SizeBytes
		}
		res.RemainingBytes = localBytes
		return nil
	})
	if err != nil {
		return prodcap.EvictionResult{}, err
	}

	for _, r := range toRemoveFiles {
		m.removeConfinedFile(prodcap.StorageCategory(r.Category), r.BlobSHA)
	}

	if res.EvictedCount > 0 {
		m.logger.InfoContext(ctx, "local cache lru eviction completed",
			"event", LogEvent,
			"op", EventCacheEvicted,
			"account_id", acct,
			"device_id", deviceID,
			"evicted_count", res.EvictedCount,
			"freed_bytes", res.FreedBytes,
			"remaining_bytes", res.RemainingBytes,
			"skipped_pinned", res.SkippedPinned,
			"skipped_unsynced", res.SkippedUnsynced,
			"protected_auth_profiles_kept", true,
		)
		m.emitEvent(ctx, acct, EventCacheEvicted, map[string]any{
			"device_id":                    deviceID,
			"evicted_count":                res.EvictedCount,
			"freed_bytes":                  res.FreedBytes,
			"remaining_bytes":              res.RemainingBytes,
			"skipped_pinned":               res.SkippedPinned,
			"skipped_unsynced":             res.SkippedUnsynced,
			"protected_auth_profiles_kept": true,
		})
	}
	return res, nil
}

// DeviceOwnedByOtherTenant reports whether deviceID already appears in
// storage_policies or storage_object_tiers under a different account_id.
// This allows API handlers to return 404 Not Found on cross-tenant device_id
// probes without leaking object existence.
func (m *Manager) DeviceOwnedByOtherTenant(ctx context.Context, deviceID string) (bool, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return false, err
	}
	deviceID = strings.TrimSpace(deviceID)
	if len(deviceID) != 26 {
		return false, nil
	}
	var count int64
	if err := m.store.DB().WithContext(ctx).
		Model(&storeprodcap.StoragePolicy{}).
		Where("device_id = ? AND account_id <> ?", deviceID, acct).
		Count(&count).Error; err != nil {
		return false, err
	}
	if count > 0 {
		return true, nil
	}
	if err := m.store.DB().WithContext(ctx).
		Model(&storeprodcap.StorageObjectTier{}).
		Where("device_id = ? AND account_id <> ?", deviceID, acct).
		Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

// ResolveDefaultDeviceID returns the first device ID with a policy or object
// in the caller's tenant, or empty string if the tenant has none yet.
func (m *Manager) ResolveDefaultDeviceID(ctx context.Context) (string, error) {
	if _, err := ports.RequireAccount(ctx); err != nil {
		return "", err
	}
	pols, err := m.policies.List(ctx, ports.ListOpts{Limit: 1})
	if err != nil {
		return "", err
	}
	if len(pols.Items) > 0 {
		return pols.Items[0].DeviceID, nil
	}
	objs, err := m.tiers.List(ctx, ports.ListOpts{Limit: 1})
	if err != nil {
		return "", err
	}
	if len(objs.Items) > 0 {
		return objs.Items[0].DeviceID, nil
	}
	return "", nil
}

// FindObjectBySHA locates a tenant-scoped object by blob SHA (and optional
// deviceID). Returns ports.ErrNotFound when absent or owned by another tenant.
func (m *Manager) FindObjectBySHA(ctx context.Context, deviceID, blobSHA string) (prodcap.StorageObject, error) {
	if _, err := ports.RequireAccount(ctx); err != nil {
		return prodcap.StorageObject{}, err
	}
	sha := strings.ToLower(strings.TrimSpace(blobSHA))
	if !isHexSHA256(sha) {
		return prodcap.StorageObject{}, ports.ErrNotFound
	}
	filter := map[string]string{"blob_sha": sha}
	if strings.TrimSpace(deviceID) != "" {
		filter["device_id"] = strings.TrimSpace(deviceID)
	}
	rows, err := m.listAllObjects(ctx, filter)
	if err != nil {
		return prodcap.StorageObject{}, err
	}
	if len(rows) == 0 {
		return prodcap.StorageObject{}, ports.ErrNotFound
	}
	return toPortObject(rows[0]), nil
}

func (m *Manager) listAllObjects(ctx context.Context, filter map[string]string) ([]storeprodcap.StorageObjectTier, error) {
	var all []storeprodcap.StorageObjectTier
	var cursor string
	for {
		page, err := m.tiers.List(ctx, ports.ListOpts{
			Limit:  200,
			Cursor: cursor,
			Filter: filter,
		})
		if err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	return all, nil
}

func (m *Manager) writeConfinedFile(category prodcap.StorageCategory, sha string, data []byte) error {
	if m.cacheDir == "" {
		return nil
	}
	if err := ValidateCategory(category); err != nil {
		return err
	}
	if !isHexSHA256(sha) {
		return fmt.Errorf("%w: invalid blob_sha", ports.ErrInvalidInput)
	}
	catDir := filepath.Join(m.cacheDir, string(category))
	if err := os.MkdirAll(catDir, 0o700); err != nil {
		return err
	}
	root, err := os.OpenRoot(catDir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()

	f, err := root.OpenFile(sha, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func (m *Manager) removeConfinedFile(category prodcap.StorageCategory, sha string) {
	if m.cacheDir == "" {
		return
	}
	// Double-check invariant before any filesystem removal.
	if err := ValidateCategory(category); err != nil {
		return
	}
	sha = strings.ToLower(strings.TrimSpace(sha))
	if !isHexSHA256(sha) {
		return
	}
	catDir := filepath.Join(m.cacheDir, string(category))
	if m.authProfilesDir != "" && pathsOverlap(catDir, m.authProfilesDir) {
		return
	}
	root, err := os.OpenRoot(catDir)
	if err != nil {
		return
	}
	defer func() { _ = root.Close() }()
	_ = root.Remove(sha)
}

func (m *Manager) emitEvent(ctx context.Context, accountID, topic string, payload map[string]any) {
	if m.bus == nil {
		return
	}
	envelope := map[string]any{
		"id":         storeprodcap.NewULID(),
		"account_id": accountID,
		"topic":      topic,
		"at":         m.clock().UTC().Format(time.RFC3339Nano),
		"payload":    payload,
	}
	raw, err := json.Marshal(envelope)
	if err != nil {
		return
	}
	_ = m.bus.Publish(ctx, topic, raw)
}

func toPortObject(r storeprodcap.StorageObjectTier) prodcap.StorageObject {
	return prodcap.StorageObject{
		ID:             r.ID,
		AccountID:      r.AccountID,
		DeviceID:       r.DeviceID,
		BlobSHA:        r.BlobSHA,
		Category:       prodcap.StorageCategory(r.Category),
		Tier:           prodcap.StorageTier(r.Tier),
		SizeBytes:      r.SizeBytes,
		Pinned:         r.Pinned,
		CloudSynced:    r.CloudSynced,
		LastAccessedAt: r.LastAccessedAt.UTC(),
	}
}

func isHexSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func pathsOverlap(a, b string) bool {
	aClean := filepath.Clean(a)
	bClean := filepath.Clean(b)
	if aClean == bClean {
		return true
	}
	if rel, err := filepath.Rel(aClean, bClean); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return true
	}
	if rel, err := filepath.Rel(bClean, aClean); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return true
	}
	return false
}

// Package manager implements the CR-009 Cloud + Host storage tiering manager,
// local cache quota enforcement, and hugod periodic LRU eviction daemon
// (CAP-STORAGE-CORE, D-057).
package manager

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

const (
	// EnvDefaultTier configures the default write storage tier ("cloud" or "host").
	EnvDefaultTier = "HUGO_STORAGE_DEFAULT_TIER"
	// EnvCompanionCapBytes overrides the default companion/thin device local cache cap.
	EnvCompanionCapBytes = "HUGO_STORAGE_COMPANION_CAP_BYTES"
	// EnvHostCapBytes overrides the default primary Desktop host local cache cap.
	EnvHostCapBytes = "HUGO_STORAGE_HOST_CAP_BYTES"

	// DefaultCompanionCapBytes is the default 2 GiB local cache cap for companion devices.
	DefaultCompanionCapBytes int64 = 2 * 1024 * 1024 * 1024
	// DefaultHostCapBytes is the default 10 GiB local cache cap for primary Desktop hosts.
	DefaultHostCapBytes int64 = 10 * 1024 * 1024 * 1024

	// DefaultEvictionPolicy is the CR-009 LRU unpinned eviction policy name.
	DefaultEvictionPolicy = "lru_unpinned"
	// DefaultEvictionInterval is the hugod quota daemon sweep interval.
	DefaultEvictionInterval = 30 * time.Second

	// ProtectedAuthProfilesDir is the on-disk directory strictly isolated from
	// local cache eviction and Clear Cache operations.
	ProtectedAuthProfilesDir = string(prodcap.ProtectedAuthProfilesCategory)

	// LogEvent is the structured log component identifier for CAP-STORAGE-CORE.
	LogEvent = "cap.cap_storage_core"

	// EventCacheEvicted is emitted when LRU quota eviction removes one or more objects.
	EventCacheEvicted = "storage.cache.evicted"
	// EventCacheCleared is emitted when Clear Cache removes objects or completes.
	EventCacheCleared = "storage.cache.cleared"
	// EventPolicyUpdated is emitted when a device storage policy is created or updated.
	EventPolicyUpdated = "storage.policy.updated"
)

// ResolveDefaultTier determines the default write storage tier for a device.
// Companion/thin devices default to "cloud"; primary Desktop hosts default to "host".
// HUGO_STORAGE_DEFAULT_TIER overrides the default when set to "cloud" or "host".
func ResolveDefaultTier(lookupEnv func(string) (string, bool), isHost bool) prodcap.StorageTier {
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	if raw, ok := lookupEnv(EnvDefaultTier); ok {
		tier := prodcap.StorageTier(strings.ToLower(strings.TrimSpace(raw)))
		if tier.ValidDefault() {
			return tier
		}
	}
	if isHost {
		return prodcap.StorageTierHost
	}
	return prodcap.StorageTierCloud
}

// ResolveDefaultCapBytes returns the default local cache quota cap in bytes.
// Companion devices default to 2 GiB (HUGO_STORAGE_COMPANION_CAP_BYTES);
// primary Desktop hosts default to 10 GiB (HUGO_STORAGE_HOST_CAP_BYTES).
func ResolveDefaultCapBytes(lookupEnv func(string) (string, bool), isHost bool) int64 {
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	envKey := EnvCompanionCapBytes
	fallback := DefaultCompanionCapBytes
	if isHost {
		envKey = EnvHostCapBytes
		fallback = DefaultHostCapBytes
	}
	if raw, ok := lookupEnv(envKey); ok {
		if parsed, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64); err == nil && parsed > 0 {
			return parsed
		}
	}
	return fallback
}

// ValidateCategory checks that cat is one of the 6 managed cache categories.
// Explicitly returns prodcap.ErrProtectedCategory for browser_auth_profiles.
func ValidateCategory(cat prodcap.StorageCategory) error {
	trimmed := prodcap.StorageCategory(strings.TrimSpace(string(cat)))
	if trimmed == prodcap.ProtectedAuthProfilesCategory {
		return fmt.Errorf("%w: %q is strictly isolated from cache operations", prodcap.ErrProtectedCategory, trimmed)
	}
	if !trimmed.Valid() {
		return fmt.Errorf("invalid storage category %q", trimmed)
	}
	return nil
}

// ParseByteSize parses human-readable byte sizes such as "2GB", "10GB",
// "512MB", "2GiB", "1.5GB", or raw integer bytes ("2147483648").
// Binary (1024-based) multipliers are used so "2GB" equals 2147483648 bytes
// (matching HUGO_STORAGE_COMPANION_CAP_BYTES) and "10GB" equals 10737418240.
func ParseByteSize(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, fmt.Errorf("byte size is required")
	}
	upper := strings.ToUpper(strings.ReplaceAll(s, " ", ""))
	type unit struct {
		suffix string
		mult   float64
	}
	units := []unit{
		{"TIB", 1024 * 1024 * 1024 * 1024},
		{"TB", 1024 * 1024 * 1024 * 1024},
		{"T", 1024 * 1024 * 1024 * 1024},
		{"GIB", 1024 * 1024 * 1024},
		{"GB", 1024 * 1024 * 1024},
		{"G", 1024 * 1024 * 1024},
		{"MIB", 1024 * 1024},
		{"MB", 1024 * 1024},
		{"M", 1024 * 1024},
		{"KIB", 1024},
		{"KB", 1024},
		{"K", 1024},
		{"B", 1},
	}

	numPart := upper
	mult := float64(1)
	for _, u := range units {
		if strings.HasSuffix(upper, u.suffix) {
			numPart = strings.TrimSuffix(upper, u.suffix)
			mult = u.mult
			break
		}
	}
	if numPart == "" {
		return 0, fmt.Errorf("invalid byte size %q", raw)
	}
	if mult == 1 {
		v, err := strconv.ParseInt(numPart, 10, 64)
		if err != nil || v <= 0 {
			return 0, fmt.Errorf("invalid byte size %q", raw)
		}
		return v, nil
	}
	f, err := strconv.ParseFloat(numPart, 64)
	if err != nil || f <= 0 {
		return 0, fmt.Errorf("invalid byte size %q", raw)
	}
	bytes := int64(f * mult)
	if bytes <= 0 {
		return 0, fmt.Errorf("invalid byte size %q", raw)
	}
	return bytes, nil
}

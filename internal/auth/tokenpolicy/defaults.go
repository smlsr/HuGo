// Package tokenpolicy implements HUGO's manageable per-class token expiry
// policies, platform min/max bounds enforcement, class-scoped session issuance
// and refresh ceiling checks, and deterministic companion/subagent
// re-authorization workflow (docs/spec/AUTH-TENANCY.md §9.2,
// docs/spec/DOMAIN-FLOWS.md F31, ticket CAP-AUTH-TOKEN-TTL).
package tokenpolicy

import (
	"fmt"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	storetp "github.com/hugo-ai/hugo/internal/store/tokenpolicy"
)

// ValidationError signals a structured 422 validation_failed refusal with a
// JSON Pointer identifying the offending field.
type ValidationError struct {
	Pointer string
	Message string
}

func (e *ValidationError) Error() string {
	if e.Pointer != "" {
		return fmt.Sprintf("validation_failed (%s): %s", e.Pointer, e.Message)
	}
	return fmt.Sprintf("validation_failed: %s", e.Message)
}

// CanonicalPlatformDefaults returns the baseline platform defaults and hard
// min/max bounds for all 5 manageable token classes (AUTH-TENANCY.md §9.2).
func CanonicalPlatformDefaults(now time.Time) map[string]storetp.PlatformTokenPolicy {
	if now.IsZero() {
		now = time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	}
	return map[string]storetp.PlatformTokenPolicy{
		storetp.ClassWebSession: {
			TokenClass:            storetp.ClassWebSession,
			MinAccessTTLSec:       60,
			MaxAccessTTLSec:       3600,
			DefaultAccessTTLSec:   900, // 15m
			MinMaxLifetimeSec:     300,
			MaxMaxLifetimeSec:     7776000, // 90d ceiling
			DefaultMaxLifetimeSec: 2592000, // 30d
			MinIdleExpirySec:      60,
			MaxIdleExpirySec:      2592000, // 30d
			DefaultIdleExpirySec:  604800,  // 7d
			ReauthGraceSec:        300,     // 5m
			UpdatedBy:             "system",
			UpdatedAt:             now,
		},
		storetp.ClassInteractiveApp: {
			TokenClass:            storetp.ClassInteractiveApp,
			MinAccessTTLSec:       60,
			MaxAccessTTLSec:       7200,
			DefaultAccessTTLSec:   900, // 15m
			MinMaxLifetimeSec:     300,
			MaxMaxLifetimeSec:     7776000, // 90d ceiling
			DefaultMaxLifetimeSec: 2592000, // 30d
			MinIdleExpirySec:      60,
			MaxIdleExpirySec:      2592000, // 30d
			DefaultIdleExpirySec:  1209600, // 14d
			ReauthGraceSec:        300,     // 5m
			UpdatedBy:             "system",
			UpdatedAt:             now,
		},
		storetp.ClassCompanionDaemon: {
			TokenClass:            storetp.ClassCompanionDaemon,
			MinAccessTTLSec:       300,
			MaxAccessTTLSec:       86400,
			DefaultAccessTTLSec:   3600, // 1h
			MinMaxLifetimeSec:     300,
			MaxMaxLifetimeSec:     7776000, // 90d ceiling
			DefaultMaxLifetimeSec: 2592000, // 30d
			MinIdleExpirySec:      60,
			MaxIdleExpirySec:      2592000, // 30d
			DefaultIdleExpirySec:  604800,  // 7d
			ReauthGraceSec:        300,     // 5m
			UpdatedBy:             "system",
			UpdatedAt:             now,
		},
		storetp.ClassSubagentWorker: {
			TokenClass:            storetp.ClassSubagentWorker,
			MinAccessTTLSec:       60,
			MaxAccessTTLSec:       3600,
			DefaultAccessTTLSec:   900, // 15m
			MinMaxLifetimeSec:     300,
			MaxMaxLifetimeSec:     604800, // 7d ceiling
			DefaultMaxLifetimeSec: 86400,  // 24h
			MinIdleExpirySec:      60,
			MaxIdleExpirySec:      86400, // 24h
			DefaultIdleExpirySec:  3600,  // 1h
			ReauthGraceSec:        300,   // 5m
			UpdatedBy:             "system",
			UpdatedAt:             now,
		},
		storetp.ClassAPIKey: {
			TokenClass:            storetp.ClassAPIKey,
			MinAccessTTLSec:       300,
			MaxAccessTTLSec:       31536000, // 365d
			DefaultAccessTTLSec:   7776000,  // 90d
			MinMaxLifetimeSec:     300,
			MaxMaxLifetimeSec:     31536000, // 365d ceiling
			DefaultMaxLifetimeSec: 31536000, // 365d
			MinIdleExpirySec:      60,
			MaxIdleExpirySec:      31536000, // 365d
			DefaultIdleExpirySec:  7776000,  // 90d
			ReauthGraceSec:        0,        // explicit rotation
			UpdatedBy:             "system",
			UpdatedAt:             now,
		},
	}
}

// ValidatePlatformPut validates a platform operator policy update and converts
// it into a store PlatformTokenPolicy row.
func ValidatePlatformPut(
	class gen.TokenClass,
	req gen.PlatformTokenPolicyPutRequest,
	existing storetp.PlatformTokenPolicy,
	updatedBy string,
	now time.Time,
) (storetp.PlatformTokenPolicy, error) {
	if !storetp.IsValidTokenClass(string(class)) {
		return storetp.PlatformTokenPolicy{}, &ValidationError{
			Pointer: "/tokenClass",
			Message: fmt.Sprintf("unsupported token_class %q", class),
		}
	}
	if req.MinAccessTtlSeconds < 60 {
		return storetp.PlatformTokenPolicy{}, &ValidationError{
			Pointer: "/min_access_ttl_seconds",
			Message: "min_access_ttl_seconds must be at least 60 seconds",
		}
	}
	if req.MaxAccessTtlSeconds < req.MinAccessTtlSeconds {
		return storetp.PlatformTokenPolicy{}, &ValidationError{
			Pointer: "/max_access_ttl_seconds",
			Message: "max_access_ttl_seconds must be greater than or equal to min_access_ttl_seconds",
		}
	}
	if req.DefaultAccessTtlSeconds < req.MinAccessTtlSeconds || req.DefaultAccessTtlSeconds > req.MaxAccessTtlSeconds {
		return storetp.PlatformTokenPolicy{}, &ValidationError{
			Pointer: "/default_access_ttl_seconds",
			Message: fmt.Sprintf("default_access_ttl_seconds must be between %d and %d", req.MinAccessTtlSeconds, req.MaxAccessTtlSeconds),
		}
	}
	if req.MaxLifetimeCeilingSeconds < 300 {
		return storetp.PlatformTokenPolicy{}, &ValidationError{
			Pointer: "/max_lifetime_ceiling_seconds",
			Message: "max_lifetime_ceiling_seconds must be at least 300 seconds",
		}
	}
	if req.MaxLifetimeCeilingSeconds < req.MaxAccessTtlSeconds {
		return storetp.PlatformTokenPolicy{}, &ValidationError{
			Pointer: "/max_lifetime_ceiling_seconds",
			Message: "max_lifetime_ceiling_seconds must be greater than or equal to max_access_ttl_seconds",
		}
	}
	if req.DefaultMaxLifetimeSeconds < 300 || req.DefaultMaxLifetimeSeconds > req.MaxLifetimeCeilingSeconds {
		return storetp.PlatformTokenPolicy{}, &ValidationError{
			Pointer: "/default_max_lifetime_seconds",
			Message: fmt.Sprintf("default_max_lifetime_seconds must be between 300 and %d", req.MaxLifetimeCeilingSeconds),
		}
	}
	if req.DefaultMaxLifetimeSeconds < req.DefaultAccessTtlSeconds {
		return storetp.PlatformTokenPolicy{}, &ValidationError{
			Pointer: "/default_max_lifetime_seconds",
			Message: "default_max_lifetime_seconds must be greater than or equal to default_access_ttl_seconds",
		}
	}
	if req.DefaultIdleExpirySeconds < 60 {
		return storetp.PlatformTokenPolicy{}, &ValidationError{
			Pointer: "/default_idle_expiry_seconds",
			Message: "default_idle_expiry_seconds must be at least 60 seconds",
		}
	}
	if req.DefaultIdleExpirySeconds > req.DefaultMaxLifetimeSeconds {
		return storetp.PlatformTokenPolicy{}, &ValidationError{
			Pointer: "/default_idle_expiry_seconds",
			Message: "default_idle_expiry_seconds must not exceed default_max_lifetime_seconds",
		}
	}

	minMaxLife := existing.MinMaxLifetimeSec
	if req.MinMaxLifetimeSec > 0 {
		minMaxLife = req.MinMaxLifetimeSec
	}
	if minMaxLife < 300 {
		minMaxLife = 300
	}
	if minMaxLife > req.MaxLifetimeCeilingSeconds {
		return storetp.PlatformTokenPolicy{}, &ValidationError{
			Pointer: "/min_max_lifetime_sec",
			Message: "min_max_lifetime_sec must not exceed max_lifetime_ceiling_seconds",
		}
	}
	minIdle := existing.MinIdleExpirySec
	if req.MinIdleExpirySec > 0 {
		minIdle = req.MinIdleExpirySec
	}
	if minIdle < 60 {
		minIdle = 60
	}
	maxIdle := req.MaxLifetimeCeilingSeconds
	if req.MaxIdleExpirySec > 0 {
		maxIdle = req.MaxIdleExpirySec
	}
	if maxIdle < minIdle {
		return storetp.PlatformTokenPolicy{}, &ValidationError{
			Pointer: "/max_idle_expiry_sec",
			Message: "max_idle_expiry_sec must be greater than or equal to min_idle_expiry_sec",
		}
	}
	if maxIdle > req.MaxLifetimeCeilingSeconds {
		return storetp.PlatformTokenPolicy{}, &ValidationError{
			Pointer: "/max_idle_expiry_sec",
			Message: "max_idle_expiry_sec must not exceed max_lifetime_ceiling_seconds",
		}
	}
	reauthGrace := existing.ReauthGraceSec
	if req.ReauthGraceSec > 0 {
		reauthGrace = req.ReauthGraceSec
	}
	if reauthGrace < 0 {
		reauthGrace = 0
	}

	return storetp.PlatformTokenPolicy{
		TokenClass:            string(class),
		MinAccessTTLSec:       req.MinAccessTtlSeconds,
		MaxAccessTTLSec:       req.MaxAccessTtlSeconds,
		DefaultAccessTTLSec:   req.DefaultAccessTtlSeconds,
		MinMaxLifetimeSec:     minMaxLife,
		MaxMaxLifetimeSec:     req.MaxLifetimeCeilingSeconds,
		DefaultMaxLifetimeSec: req.DefaultMaxLifetimeSeconds,
		MinIdleExpirySec:      minIdle,
		MaxIdleExpirySec:      maxIdle,
		DefaultIdleExpirySec:  req.DefaultIdleExpirySeconds,
		ReauthGraceSec:        reauthGrace,
		UpdatedBy:             updatedBy,
		UpdatedAt:             now.UTC(),
	}, nil
}

// ValidateTenantPut strictly enforces platform hard min/max bounds and internal
// ordering invariants before saving a tenant's TokenPolicy.
func ValidateTenantPut(
	class gen.TokenClass,
	req gen.TokenPolicyPutRequest,
	platform storetp.PlatformTokenPolicy,
) (int64, error) {
	if !storetp.IsValidTokenClass(string(class)) {
		return 0, &ValidationError{
			Pointer: "/tokenClass",
			Message: fmt.Sprintf("unsupported token_class %q", class),
		}
	}
	if req.AccessTtlSeconds < platform.MinAccessTTLSec {
		return 0, &ValidationError{
			Pointer: "/access_ttl_seconds",
			Message: fmt.Sprintf("access_ttl_seconds (%d) is below platform minimum (%d)", req.AccessTtlSeconds, platform.MinAccessTTLSec),
		}
	}
	if req.AccessTtlSeconds > platform.MaxAccessTTLSec {
		return 0, &ValidationError{
			Pointer: "/access_ttl_seconds",
			Message: fmt.Sprintf("access_ttl_seconds (%d) exceeds platform maximum (%d)", req.AccessTtlSeconds, platform.MaxAccessTTLSec),
		}
	}
	if req.MaxLifetimeSeconds < platform.MinMaxLifetimeSec || req.MaxLifetimeSeconds < 300 {
		minVal := maxInt64(platform.MinMaxLifetimeSec, 300)
		return 0, &ValidationError{
			Pointer: "/max_lifetime_seconds",
			Message: fmt.Sprintf("max_lifetime_seconds (%d) is below platform minimum (%d)", req.MaxLifetimeSeconds, minVal),
		}
	}
	if req.MaxLifetimeSeconds > platform.MaxMaxLifetimeSec {
		return 0, &ValidationError{
			Pointer: "/max_lifetime_seconds",
			Message: fmt.Sprintf("max_lifetime_seconds (%d) exceeds platform ceiling (%d)", req.MaxLifetimeSeconds, platform.MaxMaxLifetimeSec),
		}
	}
	if req.MaxLifetimeSeconds < req.AccessTtlSeconds {
		return 0, &ValidationError{
			Pointer: "/max_lifetime_seconds",
			Message: "max_lifetime_seconds must be greater than or equal to access_ttl_seconds",
		}
	}
	if req.IdleExpirySeconds < platform.MinIdleExpirySec || req.IdleExpirySeconds < 60 {
		minIdle := maxInt64(platform.MinIdleExpirySec, 60)
		return 0, &ValidationError{
			Pointer: "/idle_expiry_seconds",
			Message: fmt.Sprintf("idle_expiry_seconds (%d) is below minimum (%d)", req.IdleExpirySeconds, minIdle),
		}
	}
	if req.IdleExpirySeconds > req.MaxLifetimeSeconds {
		return 0, &ValidationError{
			Pointer: "/idle_expiry_seconds",
			Message: "idle_expiry_seconds must not exceed max_lifetime_seconds",
		}
	}
	if platform.MaxIdleExpirySec > 0 && req.IdleExpirySeconds > platform.MaxIdleExpirySec {
		return 0, &ValidationError{
			Pointer: "/idle_expiry_seconds",
			Message: fmt.Sprintf("idle_expiry_seconds (%d) exceeds platform ceiling (%d)", req.IdleExpirySeconds, platform.MaxIdleExpirySec),
		}
	}

	var notifyBefore int64
	if req.ReauthNotifyBeforeSeconds != nil {
		notifyBefore = *req.ReauthNotifyBeforeSeconds
	} else {
		notifyBefore = clampInt64(platform.ReauthGraceSec, 0, req.AccessTtlSeconds)
	}
	if notifyBefore < 0 {
		return 0, &ValidationError{
			Pointer: "/reauth_notify_before_seconds",
			Message: "reauth_notify_before_seconds must be non-negative",
		}
	}
	if notifyBefore > req.AccessTtlSeconds {
		return 0, &ValidationError{
			Pointer: "/reauth_notify_before_seconds",
			Message: "reauth_notify_before_seconds must not exceed access_ttl_seconds",
		}
	}
	return notifyBefore, nil
}

// EffectiveTokenPolicy computes the runtime gen.TokenPolicy by overlaying an
// optional tenant policy onto the active platform bounds, clamping effective
// values inside the current platform min/max ceiling.
func EffectiveTokenPolicy(tenant *storetp.TokenPolicy, platform storetp.PlatformTokenPolicy) gen.TokenPolicy {
	accessTTL := platform.DefaultAccessTTLSec
	maxLife := platform.DefaultMaxLifetimeSec
	idleExp := platform.DefaultIdleExpirySec
	notifyBefore := platform.ReauthGraceSec
	updatedAt := platform.UpdatedAt

	if tenant != nil {
		accessTTL = clampInt64(tenant.AccessTTLSec, platform.MinAccessTTLSec, platform.MaxAccessTTLSec)
		maxLife = clampInt64(tenant.MaxLifetimeSec, maxInt64(platform.MinMaxLifetimeSec, accessTTL), platform.MaxMaxLifetimeSec)
		idleMax := maxLife
		if platform.MaxIdleExpirySec > 0 && platform.MaxIdleExpirySec < idleMax {
			idleMax = platform.MaxIdleExpirySec
		}
		idleExp = clampInt64(tenant.IdleExpirySec, maxInt64(platform.MinIdleExpirySec, 60), idleMax)
		notifyBefore = tenant.ReauthGraceSec
		if !tenant.UpdatedAt.IsZero() {
			updatedAt = tenant.UpdatedAt
		}
	}
	notifyBefore = clampInt64(notifyBefore, 0, accessTTL)

	minAccess := platform.MinAccessTTLSec
	maxAccess := platform.MaxAccessTTLSec
	minMaxLife := platform.MinMaxLifetimeSec
	if minMaxLife < 300 {
		minMaxLife = 300
	}
	maxCeiling := platform.MaxMaxLifetimeSec
	minIdle := platform.MinIdleExpirySec
	if minIdle < 60 {
		minIdle = 60
	}
	maxIdle := platform.MaxIdleExpirySec
	if maxIdle < minIdle {
		maxIdle = maxCeiling
	}
	return gen.TokenPolicy{
		TokenClass:                  gen.TokenClass(platform.TokenClass),
		AccessTtlSeconds:            accessTTL,
		MaxLifetimeSeconds:          maxLife,
		IdleExpirySeconds:           idleExp,
		ReauthNotifyBeforeSeconds:   notifyBefore,
		ReauthGraceSec:              notifyBefore,
		PlatformMinAccessTtlSeconds: &minAccess,
		PlatformMaxAccessTtlSeconds: &maxAccess,
		MinMaxLifetimeSec:           &minMaxLife,
		PlatformMaxLifetimeSeconds:  &maxCeiling,
		MinIdleExpirySec:            &minIdle,
		MaxIdleExpirySec:            &maxIdle,
		UpdatedAt:                   updatedAt.UTC(),
	}
}

// ToGenPlatformPolicy converts a store PlatformTokenPolicy into its OpenAPI DTO.
func ToGenPlatformPolicy(p storetp.PlatformTokenPolicy) gen.PlatformTokenPolicy {
	minMaxLife := p.MinMaxLifetimeSec
	if minMaxLife < 300 {
		minMaxLife = 300
	}
	minIdle := p.MinIdleExpirySec
	if minIdle < 60 {
		minIdle = 60
	}
	maxIdle := p.MaxIdleExpirySec
	if maxIdle < minIdle {
		maxIdle = p.MaxMaxLifetimeSec
	}
	reauthGrace := p.ReauthGraceSec
	if reauthGrace < 0 {
		reauthGrace = 0
	}
	return gen.PlatformTokenPolicy{
		TokenClass:                gen.TokenClass(p.TokenClass),
		DefaultAccessTtlSeconds:   p.DefaultAccessTTLSec,
		DefaultMaxLifetimeSeconds: p.DefaultMaxLifetimeSec,
		DefaultIdleExpirySeconds:  p.DefaultIdleExpirySec,
		MinAccessTtlSeconds:       p.MinAccessTTLSec,
		MaxAccessTtlSeconds:       p.MaxAccessTTLSec,
		MinMaxLifetimeSec:         minMaxLife,
		MaxLifetimeCeilingSeconds: p.MaxMaxLifetimeSec,
		MinIdleExpirySec:          minIdle,
		MaxIdleExpirySec:          maxIdle,
		ReauthGraceSec:            reauthGrace,
		UpdatedAt:                 p.UpdatedAt.UTC(),
	}
}

func clampInt64(v, lo, hi int64) int64 {
	if hi < lo {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

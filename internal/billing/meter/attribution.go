package meter

import (
	"errors"
	"fmt"
	"strings"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// ErrCredentialPlaneConflict indicates a usage record attempted to mix
// platform-managed and tenant BYOK credential attribution markers.
var ErrCredentialPlaneConflict = errors.New("meter: credential_source plane conflict")

const (
	// CredentialSourcePlatformManaged tags platform-funded Inference-as-a-Service usage.
	CredentialSourcePlatformManaged = "platform_managed"
	// CredentialSourceTenantBYOK tags tenant/user BYOK usage.
	CredentialSourceTenantBYOK = "tenant_byok"
	// CredentialSourcePlatformNone tags local execution that uses neither platform pools nor tenant BYOK.
	CredentialSourcePlatformNone = "platform_none"
)

var (
	platformPlaneTagKeys = []string{"bifrost_pool", "platform_secret_ref"}
	tenantPlaneTagKeys   = []string{"credential_id", "tenant_credential_id", "byok_credential_id", "byok_key_ref"}

	reservedAttributionTagKeys = func() map[string]bool {
		m := map[string]bool{"credential_source": true}
		for _, k := range platformPlaneTagKeys {
			m[k] = true
		}
		for _, k := range tenantPlaneTagKeys {
			m[k] = true
		}
		return m
	}()
)

// ResolveCredentialSource maps a usage record's HostedBy mode to the canonical
// low-cardinality `credential_source` telemetry and ledger attribute. Returns ""
// for an unknown HostedBy so callers can fail closed.
func ResolveCredentialSource(h ports.HostedBy) string {
	switch h {
	case ports.HostedByBYOK:
		return CredentialSourceTenantBYOK
	case ports.HostedByHugoCloud, ports.HostedByPlatformIncluded:
		return CredentialSourcePlatformManaged
	case ports.HostedByLocal:
		return CredentialSourcePlatformNone
	default:
		return ""
	}
}

// ApplyCredentialSource canonicalizes reserved attribution tag keys (lower+trim),
// rejects conflicting case/whitespace variants and cross-plane markers, and
// stamps Tags["credential_source"].
func ApplyCredentialSource(rec *ports.UsageRecord) (string, error) {
	if rec == nil {
		return "", fmt.Errorf("%w: usage record is required", ports.ErrInvalidInput)
	}
	expected := ResolveCredentialSource(rec.HostedBy)
	if expected == "" {
		return "", fmt.Errorf("%w: unsupported hosted_by %q", ports.ErrInvalidInput, rec.HostedBy)
	}

	tags := make(map[string]string, len(rec.Tags)+1)
	reserved := make(map[string]string, 4)
	for k, v := range rec.Tags {
		ck := strings.ToLower(strings.TrimSpace(k))
		if reservedAttributionTagKeys[ck] {
			cv := strings.TrimSpace(v)
			if cv == "" {
				continue
			}
			if prev, exists := reserved[ck]; exists && !strings.EqualFold(prev, cv) {
				return "", fmt.Errorf("%w: %w: conflicting values for tag %q",
					ports.ErrInvalidInput, ErrCredentialPlaneConflict, ck)
			}
			reserved[ck] = cv
			continue
		}
		tags[k] = v
	}

	if existing := strings.ToLower(reserved["credential_source"]); existing != "" && existing != expected {
		return "", fmt.Errorf("%w: %w: credential_source %q conflicts with hosted_by %q (expected %q)",
			ports.ErrInvalidInput, ErrCredentialPlaneConflict, reserved["credential_source"], rec.HostedBy, expected)
	}

	switch rec.HostedBy {
	case ports.HostedByBYOK:
		for _, k := range platformPlaneTagKeys {
			if reserved[k] != "" {
				return "", fmt.Errorf("%w: %w: tenant_byok usage cannot carry platform tag %q",
					ports.ErrInvalidInput, ErrCredentialPlaneConflict, k)
			}
		}
	case ports.HostedByHugoCloud, ports.HostedByPlatformIncluded:
		for _, k := range tenantPlaneTagKeys {
			if reserved[k] != "" {
				return "", fmt.Errorf("%w: %w: platform_managed usage cannot carry tenant tag %q",
					ports.ErrInvalidInput, ErrCredentialPlaneConflict, k)
			}
		}
	case ports.HostedByLocal:
		for _, k := range platformPlaneTagKeys {
			if reserved[k] != "" {
				return "", fmt.Errorf("%w: %w: local usage cannot carry platform tag %q",
					ports.ErrInvalidInput, ErrCredentialPlaneConflict, k)
			}
		}
	}

	if pool := reserved["bifrost_pool"]; pool != "" {
		tags["bifrost_pool"] = pool
	}
	tags["credential_source"] = expected
	rec.Tags = tags
	return expected, nil
}

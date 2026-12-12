// Package mcpgateway implements HUGO's Cloud MCP Gateway (ticket MCP-GATEWAY,
// CR-007): account-level shared MCP server connections (`runs_on: gateway`),
// KMS envelope-encrypted OAuth token storage with single-flight refresh,
// CR-007 managed cloud Browser MCP credential injection and SSRF egress guard,
// and server-sent event ingestion into `app_event` routine triggers.
package mcpgateway

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	gen "github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/browser/cloudmcp"
	mcphttp "github.com/hugo-ai/hugo/internal/mcp/http"
	mcpoauth "github.com/hugo-ai/hugo/internal/mcp/oauth"
	"github.com/hugo-ai/hugo/internal/mcp/registry"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log event emitted by MCP-GATEWAY.
	LogEvent = "mcp.mcp_gateway"

	// DefaultTokenKMSKeySecretRef is the canonical ports.Secrets reference for
	// the KMS token-encryption KEK (KMS_KEY_TOKENS), falling back to
	// vault.DefaultKMSKeySecretRef (KMS_KEY_DATA) when unset.
	DefaultTokenKMSKeySecretRef = "env:KMS_KEY_TOKENS"

	// Connection status constants persisted in mcp_gateway_connections.status.
	StatusConnected    = "connected"
	StatusExpired      = "expired"
	StatusAuthRequired = "auth_required"
	StatusRevoked      = "revoked"
	StatusError        = "error"

	tokenEnvelopeVersion1 = byte(0x01)
	dekSizeBytes          = 32
	gcmNonceSizeBytes     = 12
	maxRefreshBodyBytes   = 1 << 20 // 1 MiB
	maxRevokeBodyBytes    = 64 << 10
)

var (
	// ErrInvalidCiphertext indicates an mcp_gateway_connections token envelope
	// is malformed, tampered, or bound to a different (account_id, server_id).
	ErrInvalidCiphertext = errors.New("mcpgateway: invalid or tampered token ciphertext")

	// ErrTokenNotFound indicates no OAuth gateway connection token exists for
	// the requested server in the caller's account.
	ErrTokenNotFound = fmt.Errorf("%w: gateway oauth token not found", ports.ErrNotFound)

	// ErrRefreshFailed indicates an OAuth token refresh failed and operator
	// re-sign-in is required.
	ErrRefreshFailed = errors.New("mcpgateway: oauth token refresh failed")

	// ErrTokenRevoked indicates the server's OAuth gateway connection was revoked.
	ErrTokenRevoked = errors.New("mcpgateway: oauth token revoked")

	// ErrSSRFBlocked wraps cloudmcp.ErrSSRFBlocked when a gateway or
	// custom-mcp-browser endpoint targets a private, loopback, link-local, or
	// cloud metadata address.
	ErrSSRFBlocked = cloudmcp.ErrSSRFBlocked

	// ErrVaultUnconfigured indicates no KMS KeyWrapper was configured for token encryption.
	ErrVaultUnconfigured = errors.New("mcpgateway: kms key wrapper not configured")

	// ErrSecretRefNotAllowed indicates a tenant-controlled config referenced a
	// non-tenant-scoped or process-wide secret ref (for example env:KMS_KEY_DATA).
	ErrSecretRefNotAllowed = fmt.Errorf("%w: tenant secret reference not allowed", mcphttp.ErrAuthRequired)

	// ErrPlatformSecretHostDenied indicates a backend attempted to attach platform
	// provider credentials to an untrusted or unpinned endpoint host.
	ErrPlatformSecretHostDenied = fmt.Errorf("%w: platform credentials refused for untrusted host", cloudmcp.ErrCredentialsUnavailable)
)

// ConnectionRepo persists tenant-scoped mcp_gateway_connections rows.
// *mcpskills.MCPGatewayConnectionRepo satisfies this interface directly.
type ConnectionRepo interface {
	ports.Repo[mcpskills.MCPGatewayConnection]
	GetByServerID(ctx context.Context, serverID string) (mcpskills.MCPGatewayConnection, error)
}

// ConnectionStatus is a safe, metadata-only projection of a gateway OAuth
// connection. It never carries ciphertext or token strings.
type ConnectionStatus struct {
	ID        string     `json:"id"`
	AccountID string     `json:"account_id"`
	ServerID  string     `json:"server_id"`
	Status    string     `json:"status"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	HasToken  bool       `json:"has_token"`
}

// EndpointPolicy governs outbound SSRF validation for gateway upstream servers,
// OAuth token refresh endpoints, and CR-007 Browser MCP backends.
// Cloud metadata addresses (169.254.169.254, 169.254.0.0/16, 100.100.100.200,
// fd00:ec2::254, metadata.google.internal, etc.) are ALWAYS blocked even when
// non-prod local/fake loopback endpoints are allowlisted.
type EndpointPolicy struct {
	// AllowPrivateEndpoints permits private/loopback/plaintext HTTP endpoints
	// globally for non-prod local/fake testing, while still unconditionally
	// blocking cloud metadata endpoints.
	AllowPrivateEndpoints bool

	// OrgPrivateAllowlist maps accountID -> list of non-prod allowlisted hosts
	// (for example "127.0.0.1", "localhost", "hugo-fakes") permitted to accept
	// private/plaintext endpoints for that org. Cloud metadata hosts remain
	// unconditionally blocked.
	OrgPrivateAllowlist map[string][]string

	// TrustedPlatformHosts optionally allows operator-pinned hostnames per
	// managed Browser MCP backend kind (`browserbase-mcp`, `kernel-mcp`) that
	// are permitted to receive platform credentials in addition to the official
	// provider domains.
	TrustedPlatformHosts map[ports.BrowserBackendKind][]string

	// Resolver overrides DNS resolution for deterministic SSRF testing.
	Resolver cloudmcp.Resolver
}

var (
	alwaysBlockedMetadataAddrs = []netip.Addr{
		netip.MustParseAddr("169.254.169.254"),
		netip.MustParseAddr("100.100.100.200"),
		netip.MustParseAddr("fd00:ec2::254"),
	}
	alwaysBlockedMetadataPrefixes = []netip.Prefix{
		netip.MustParsePrefix("169.254.0.0/16"), // AWS/GCP/Azure link-local IMDS
		netip.MustParsePrefix("fe80::/10"),      // IPv6 link-local
	}
	alwaysBlockedMetadataHosts = map[string]struct{}{
		"metadata":                   {},
		"metadata.google.internal":   {},
		"metadata.goog":              {},
		"metadata.azure.internal":    {},
		"instance-data":              {},
		"instance-data.ec2.internal": {},
	}
)

func isCloudMetadataHost(rawHost string) bool {
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(rawHost), "."))
	if host == "" {
		return false
	}
	if _, ok := alwaysBlockedMetadataHosts[host]; ok {
		return true
	}
	if strings.HasSuffix(host, ".internal") && strings.Contains(host, "metadata") {
		return true
	}
	if addr, err := parseHostIPForMetadata(host); err == nil {
		addr = addr.Unmap()
		for _, blocked := range alwaysBlockedMetadataAddrs {
			if addr == blocked {
				return true
			}
		}
		for _, pfx := range alwaysBlockedMetadataPrefixes {
			if pfx.Contains(addr) {
				return true
			}
		}
	}
	return false
}

// parseHostIPForMetadata parses standard and obfuscated IPv4/IPv6 literals so
// metadata targets like 0xa9fea9fe or 2852039166 cannot bypass metadata checks.
func parseHostIPForMetadata(host string) (netip.Addr, error) {
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr, nil
	}
	if i := strings.IndexByte(host, '%'); i > 0 {
		if addr, err := netip.ParseAddr(host[:i]); err == nil {
			return addr, nil
		}
	}
	if !strings.ContainsAny(host, ":[] ") {
		parts := strings.Split(host, ".")
		if len(parts) >= 1 && len(parts) <= 4 {
			vals := make([]uint64, len(parts))
			ok := true
			for i, p := range parts {
				if p == "" {
					ok = false
					break
				}
				v, err := strconv.ParseUint(p, 0, 64)
				if err != nil {
					ok = false
					break
				}
				vals[i] = v
			}
			if ok {
				var combined uint32
				switch len(vals) {
				case 1:
					if vals[0] <= 0xffffffff {
						combined = uint32(vals[0])
						return netip.AddrFrom4([4]byte{byte(combined >> 24), byte(combined >> 16), byte(combined >> 8), byte(combined)}), nil
					}
				case 2:
					if vals[0] <= 0xff && vals[1] <= 0xffffff {
						combined = uint32(vals[0]<<24 | vals[1])
						return netip.AddrFrom4([4]byte{byte(combined >> 24), byte(combined >> 16), byte(combined >> 8), byte(combined)}), nil
					}
				case 3:
					if vals[0] <= 0xff && vals[1] <= 0xff && vals[2] <= 0xffff {
						combined = uint32(vals[0]<<24 | vals[1]<<16 | vals[2])
						return netip.AddrFrom4([4]byte{byte(combined >> 24), byte(combined >> 16), byte(combined >> 8), byte(combined)}), nil
					}
				case 4:
					if vals[0] <= 0xff && vals[1] <= 0xff && vals[2] <= 0xff && vals[3] <= 0xff {
						combined = uint32(vals[0]<<24 | vals[1]<<16 | vals[2]<<8 | vals[3])
						return netip.AddrFrom4([4]byte{byte(combined >> 24), byte(combined >> 16), byte(combined >> 8), byte(combined)}), nil
					}
				}
			}
		}
	}
	return netip.Addr{}, errors.New("not an IP literal")
}

// allowPrivateFor returns whether private/loopback endpoints are allowed for
// (accountID, host, strictCustomBrowser). When strictCustomBrowser is true,
// only explicit OrgPrivateAllowlist entries permit private hosts (global
// AllowPrivateEndpoints does not relax custom-mcp-browser SSRF checks unless
// the host is explicitly allowlisted for that org). Cloud metadata targets are
// NEVER allowed under any mode.
func (p EndpointPolicy) allowPrivateFor(accountID, host string, strictCustomBrowser bool) bool {
	if isCloudMetadataHost(host) {
		return false
	}
	normalizedHost := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if p.OrgPrivateAllowlist != nil && normalizedHost != "" {
		for _, allowed := range p.OrgPrivateAllowlist[strings.TrimSpace(accountID)] {
			cand := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(allowed), "."))
			if cand != "" && cand == normalizedHost {
				return true
			}
		}
	}
	if strictCustomBrowser {
		return false
	}
	return p.AllowPrivateEndpoints
}

// ValidateURL validates rawURL under p and returns the parsed URL plus whether
// private endpoints are permitted for its HTTP client.
func (p EndpointPolicy) ValidateURL(accountID, rawURL string, strictCustomBrowser bool) (*url.URL, bool, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil, false, fmt.Errorf("%w: endpoint url is required", ports.ErrInvalidInput)
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return nil, false, fmt.Errorf("%w: invalid endpoint url", ports.ErrInvalidInput)
	}
	host := strings.TrimSpace(parsed.Hostname())
	if isCloudMetadataHost(host) {
		return nil, false, fmt.Errorf("%w: cloud metadata endpoint %q refused", ErrSSRFBlocked, host)
	}
	allowPrivate := p.allowPrivateFor(accountID, host, strictCustomBrowser)
	u, err := cloudmcp.ValidateEndpointURL(trimmed, allowPrivate)
	if err != nil {
		return nil, false, err
	}
	return u, allowPrivate, nil
}

// HTTPClient returns an SSRF-hardened *http.Client honoring p for the target.
func (p EndpointPolicy) HTTPClient(timeout time.Duration, allowPrivate bool) *http.Client {
	return cloudmcp.NewSafeHTTPClient(timeout, allowPrivate, p.Resolver)
}

var officialPlatformBrowserHostSuffixes = map[ports.BrowserBackendKind][]string{
	ports.BrowserBackendBrowserbaseMCP: {"browserbase.com"},
	ports.BrowserBackendKernelMCP:      {"onkernel.com", "kernel.sh"},
}

var fakePlatformBrowserPathPrefix = map[ports.BrowserBackendKind]string{
	ports.BrowserBackendBrowserbaseMCP: "/fake/browser-mcp/browserbase",
	ports.BrowserBackendKernelMCP:      "/fake/browser-mcp/kernel",
}

// IsTrustedPlatformEndpoint reports whether rawURL targets an operator-pinned
// or official managed provider host authorized to receive process-wide platform
// browser credentials (`BROWSERBASE_API_KEY`, `BROWSERBASE_PROJECT_ID`,
// `KERNEL_API_KEY`). Untrusted tenant hosts and `custom-mcp-browser` always
// return false so platform secrets can never be exfiltrated via tenant URLs.
func (p EndpointPolicy) IsTrustedPlatformEndpoint(kind ports.BrowserBackendKind, rawURL string) bool {
	if kind != ports.BrowserBackendBrowserbaseMCP && kind != ports.BrowserBackendKernelMCP {
		return false
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u == nil {
		return false
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(u.Hostname()), "."))
	if host == "" || isCloudMetadataHost(host) {
		return false
	}

	// 1. Official provider HTTPS endpoints.
	if scheme == "https" {
		for _, suffix := range officialPlatformBrowserHostSuffixes[kind] {
			if host == suffix || strings.HasSuffix(host, "."+suffix) {
				return true
			}
		}
	}

	// 2. Explicitly operator-pinned trusted hosts (HTTPS, or HTTP when AllowPrivateEndpoints).
	if p.TrustedPlatformHosts != nil {
		for _, pinned := range p.TrustedPlatformHosts[kind] {
			cand := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(pinned), "."))
			if cand == "" || isCloudMetadataHost(cand) {
				continue
			}
			if host == cand && (scheme == "https" || (scheme == "http" && p.AllowPrivateEndpoints)) {
				return true
			}
		}
	}

	// 3. Local dev/test hugo-fakes endpoints when AllowPrivateEndpoints is explicitly enabled.
	if p.AllowPrivateEndpoints && (scheme == "http" || scheme == "https") {
		if wantPrefix := fakePlatformBrowserPathPrefix[kind]; wantPrefix != "" {
			if isLocalFakePlatformHost(host) && (u.Path == wantPrefix || strings.HasPrefix(u.Path, wantPrefix+"/")) {
				return true
			}
		}
	}
	return false
}

func isLocalFakePlatformHost(host string) bool {
	switch host {
	case "127.0.0.1", "localhost", "::1", "hugo-fakes":
		return true
	default:
		return false
	}
}

// SecretScrubber redacts OAuth tokens, BYOK API keys, provider auth headers,
// Live View tokens, query parameters, JSON-escaped values, and KEY=value
// credential assignments before text reaches responses, errors, or logs.
type SecretScrubber struct {
	inner *vault.Scrubber
}

var (
	providerHeaderKVPattern = regexp.MustCompile(
		`(?i)(x-bb-api-key|x-kernel-api-key|x-api-key|x-auth-token|authorization|proxy-authorization)(\\?"?\s*[:=]\s*\\?"?)(?:(?:bearer|basic|token)\s+)?([^\s"',;}\\]+)`,
	)
	secretAssignPattern = regexp.MustCompile(
		`(?i)\b(access_token|refresh_token|id_token|client_secret|api_key|apikey|browserbase_api_key|kernel_api_key|kms_key_tokens|token_ciphertext|secret_enc|password|passwd)(\\?"?\s*[:=]\s*\\?"?)([^\s"',;}\\]+)`,
	)
	querySecretPattern = regexp.MustCompile(
		`(?i)([?&](?:access_token|refresh_token|api_key|apikey|token|key|secret|client_secret)=)([^&\s"'<>]+)`,
	)
	liveViewTokenRegex = regexp.MustCompile(`\blv_[A-Za-z0-9_.-]{6,}\b`)
	liveViewPathRegex  = regexp.MustCompile(`(?i)(/live-view/)([^\s"'&<>?#]+)`)
)

// NewSecretScrubber creates a SecretScrubber backed by vault.Scrubber.
func NewSecretScrubber() *SecretScrubber {
	return &SecretScrubber{inner: vault.NewScrubber()}
}

// Register adds a secret literal (and its URL-encoded, base64, and JSON-escaped
// variants) to the scrubber. Values shorter than 4 non-space bytes are ignored.
func (s *SecretScrubber) Register(secret string) {
	if s == nil || s.inner == nil {
		return
	}
	trimmed := strings.TrimSpace(secret)
	if len(trimmed) < 4 {
		return
	}
	s.inner.Register(secret)
	if trimmed != secret {
		s.inner.Register(trimmed)
	}
	// Also register raw/JSON-escaped quote variant when quotes or backslashes appear.
	if b, err := json.Marshal(trimmed); err == nil && len(b) > 2 {
		escaped := string(b[1 : len(b)-1])
		if escaped != trimmed && len(escaped) >= 4 {
			s.inner.Register(escaped)
		}
	}
	// Register standard and raw base64 of the raw secret as well as trimmed.
	for _, enc := range []string{
		base64.StdEncoding.EncodeToString([]byte(trimmed)),
		base64.RawStdEncoding.EncodeToString([]byte(trimmed)),
		url.QueryEscape(trimmed),
	} {
		if len(enc) >= 4 && enc != trimmed {
			s.inner.Register(enc)
		}
	}
}

// Scrub redacts all registered secrets and common token/header/KEY=value patterns.
func (s *SecretScrubber) Scrub(text string) string {
	if text == "" {
		return ""
	}
	out := text
	if s != nil && s.inner != nil {
		out = s.inner.ScrubString(out)
	}
	out = providerHeaderKVPattern.ReplaceAllString(out, "${1}${2}"+telemetry.RedactedPlaceholder)
	out = secretAssignPattern.ReplaceAllString(out, "${1}${2}"+telemetry.RedactedPlaceholder)
	out = querySecretPattern.ReplaceAllString(out, "${1}"+telemetry.RedactedPlaceholder)
	out = liveViewPathRegex.ReplaceAllString(out, "${1}"+telemetry.RedactedPlaceholder)
	out = liveViewTokenRegex.ReplaceAllString(out, telemetry.RedactedPlaceholder)
	out = telemetry.ScrubString(out, true)
	return out
}

// ScrubBytes scrubs a byte slice and returns a sanitized copy.
func (s *SecretScrubber) ScrubBytes(b []byte) []byte {
	if len(b) == 0 {
		return nil
	}
	return []byte(s.Scrub(string(b)))
}

// ScrubAny recursively scrubs strings inside JSON-compatible maps and slices.
func (s *SecretScrubber) ScrubAny(v any) any {
	switch tv := v.(type) {
	case nil:
		return nil
	case string:
		return s.Scrub(tv)
	case []any:
		out := make([]any, len(tv))
		for i, item := range tv {
			out[i] = s.ScrubAny(item)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(tv))
		for k, val := range tv {
			if isSensitiveHeaderOrFieldKey(k) {
				out[k] = telemetry.RedactedPlaceholder
				continue
			}
			out[k] = s.ScrubAny(val)
		}
		return out
	default:
		return v
	}
}

func isSensitiveHeaderOrFieldKey(key string) bool {
	k := strings.ToLower(strings.TrimSpace(key))
	switch k {
	case "authorization", "proxy-authorization", "x-bb-api-key", "x-kernel-api-key",
		"x-api-key", "x-auth-token", "access_token", "refresh_token", "id_token",
		"client_secret", "token_ciphertext", "secret_enc", "api_key":
		return true
	default:
		return false
	}
}

// NewKeyWrapperFromSecrets resolves a KMS vault.KeyWrapper from ports.Secrets,
// checking env:KMS_KEY_TOKENS first and falling back to env:KMS_KEY_DATA.
func NewKeyWrapperFromSecrets(ctx context.Context, secrets ports.Secrets) (vault.KeyWrapper, error) {
	if secrets == nil {
		return nil, fmt.Errorf("%w: secrets store is required", ErrVaultUnconfigured)
	}
	refs := []string{DefaultTokenKMSKeySecretRef, vault.DefaultKMSKeySecretRef}
	var lastErr error
	for _, ref := range refs {
		raw, err := secrets.Get(ctx, ref)
		if err != nil {
			lastErr = err
			continue
		}
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || trimmed == "__GENERATE_HEX32__" {
			continue
		}
		if strings.HasPrefix(strings.ToLower(trimmed), string(ports.SecretSchemeGSM)+":") {
			w, err := vault.NewKeyWrapperFromSecrets(ctx, secrets, trimmed)
			if err == nil {
				return w, nil
			}
			lastErr = err
			continue
		}
		if vault.IsGCPKMSKeyName(trimmed) {
			return vault.NewGCPKMSWrapper(vault.GCPKMSConfig{KeyName: trimmed})
		}
		w, err := vault.NewLocalKeyRingFromString(trimmed)
		if err == nil {
			return w, nil
		}
		lastErr = err
	}
	if lastErr != nil {
		return nil, fmt.Errorf("%w: %v", ErrVaultUnconfigured, lastErr)
	}
	return nil, fmt.Errorf("%w: neither %s nor %s is configured", ErrVaultUnconfigured, DefaultTokenKMSKeySecretRef, vault.DefaultKMSKeySecretRef)
}

// TokenEnvelopeCipher performs AES-256-GCM per-record DEK envelope encryption
// for mcp_gateway_connections.token_ciphertext, binding `(account_id, server_id)`
// into both DEK-wrap AAD and payload AEAD AAD so ciphertext cannot be
// transplanted across tenants or servers.
type TokenEnvelopeCipher struct {
	wrapper vault.KeyWrapper
}

// NewTokenEnvelopeCipher constructs a TokenEnvelopeCipher backed by wrapper.
func NewTokenEnvelopeCipher(wrapper vault.KeyWrapper) (*TokenEnvelopeCipher, error) {
	if wrapper == nil {
		return nil, fmt.Errorf("%w: key wrapper is required", ErrVaultUnconfigured)
	}
	return &TokenEnvelopeCipher{wrapper: wrapper}, nil
}

func tokenDEKAAD(accountID, serverID string) []byte {
	return []byte("hugo:mcpgateway:dek:v1|" + accountID + "|" + serverID)
}

func tokenPayloadAAD(accountID, serverID string) []byte {
	return []byte("hugo:mcpgateway:token:v1|" + accountID + "|" + serverID)
}

// Seal encrypts tok under a fresh random 32-byte AES-256-GCM DEK wrapped by
// KMS and returns a self-describing versioned binary envelope.
func (c *TokenEnvelopeCipher) Seal(ctx context.Context, accountID, serverID string, tok mcpoauth.StoredToken) ([]byte, error) {
	if c == nil || c.wrapper == nil {
		return nil, ErrVaultUnconfigured
	}
	accountID = strings.TrimSpace(accountID)
	serverID = strings.TrimSpace(serverID)
	if accountID == "" || serverID == "" {
		return nil, fmt.Errorf("%w: account_id and server_id are required", ports.ErrInvalidInput)
	}

	plain, err := json.Marshal(tok)
	if err != nil {
		return nil, errors.New("mcpgateway: marshal token payload failed")
	}
	defer zeroBytes(plain)

	dek := make([]byte, dekSizeBytes)
	if _, err := io.ReadFull(rand.Reader, dek); err != nil {
		return nil, errors.New("mcpgateway: generate token DEK failed")
	}
	defer zeroBytes(dek)

	wrappedDEK, keyVersion, err := c.wrapper.WrapDEK(ctx, dek, tokenDEKAAD(accountID, serverID))
	if err != nil {
		return nil, errors.New("mcpgateway: wrap token DEK failed")
	}
	keyVersion = strings.TrimSpace(keyVersion)
	if keyVersion == "" || len(keyVersion) > 0xFFFF || len(wrappedDEK) == 0 || len(wrappedDEK) > 0xFFFF {
		return nil, errors.New("mcpgateway: invalid wrapped DEK metadata")
	}

	block, err := aes.NewCipher(dek)
	if err != nil {
		return nil, errors.New("mcpgateway: initialize token cipher failed")
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, errors.New("mcpgateway: initialize token AEAD failed")
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, errors.New("mcpgateway: generate token nonce failed")
	}
	ct := gcm.Seal(nil, nonce, plain, tokenPayloadAAD(accountID, serverID))

	// Binary envelope v1:
	// [1B version][2B keyVersionLen][keyVersion][2B wrappedDEKLen][wrappedDEK][12B nonce][ct+tag]
	buf := make([]byte, 1+2+len(keyVersion)+2+len(wrappedDEK)+len(nonce)+len(ct))
	off := 0
	buf[off] = tokenEnvelopeVersion1
	off++
	binary.BigEndian.PutUint16(buf[off:off+2], uint16(len(keyVersion)))
	off += 2
	copy(buf[off:off+len(keyVersion)], keyVersion)
	off += len(keyVersion)
	binary.BigEndian.PutUint16(buf[off:off+2], uint16(len(wrappedDEK)))
	off += 2
	copy(buf[off:off+len(wrappedDEK)], wrappedDEK)
	off += len(wrappedDEK)
	copy(buf[off:off+len(nonce)], nonce)
	off += len(nonce)
	copy(buf[off:], ct)
	return buf, nil
}

// Open unwraps the DEK via KMS and decrypts ciphertext bound to (accountID, serverID).
func (c *TokenEnvelopeCipher) Open(ctx context.Context, accountID, serverID string, ciphertext []byte) (mcpoauth.StoredToken, error) {
	if c == nil || c.wrapper == nil {
		return mcpoauth.StoredToken{}, ErrVaultUnconfigured
	}
	accountID = strings.TrimSpace(accountID)
	serverID = strings.TrimSpace(serverID)
	if accountID == "" || serverID == "" {
		return mcpoauth.StoredToken{}, fmt.Errorf("%w: account_id and server_id are required", ports.ErrInvalidInput)
	}
	if len(ciphertext) < 1+2+1+2+1+gcmNonceSizeBytes+16 {
		return mcpoauth.StoredToken{}, ErrInvalidCiphertext
	}
	off := 0
	if ciphertext[off] != tokenEnvelopeVersion1 {
		return mcpoauth.StoredToken{}, ErrInvalidCiphertext
	}
	off++
	kvLen := int(binary.BigEndian.Uint16(ciphertext[off : off+2]))
	off += 2
	if kvLen == 0 || off+kvLen+2 > len(ciphertext) {
		return mcpoauth.StoredToken{}, ErrInvalidCiphertext
	}
	keyVersion := string(ciphertext[off : off+kvLen])
	off += kvLen
	wdekLen := int(binary.BigEndian.Uint16(ciphertext[off : off+2]))
	off += 2
	if wdekLen == 0 || off+wdekLen+gcmNonceSizeBytes+16 > len(ciphertext) {
		return mcpoauth.StoredToken{}, ErrInvalidCiphertext
	}
	wrappedDEK := ciphertext[off : off+wdekLen]
	off += wdekLen
	nonce := ciphertext[off : off+gcmNonceSizeBytes]
	off += gcmNonceSizeBytes
	sealed := ciphertext[off:]

	dek, err := c.wrapper.UnwrapDEK(ctx, keyVersion, wrappedDEK, tokenDEKAAD(accountID, serverID))
	if err != nil {
		return mcpoauth.StoredToken{}, ErrInvalidCiphertext
	}
	defer zeroBytes(dek)
	if len(dek) != dekSizeBytes {
		return mcpoauth.StoredToken{}, ErrInvalidCiphertext
	}

	block, err := aes.NewCipher(dek)
	if err != nil {
		return mcpoauth.StoredToken{}, ErrInvalidCiphertext
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return mcpoauth.StoredToken{}, ErrInvalidCiphertext
	}

	plain, err := gcm.Open(nil, nonce, sealed, tokenPayloadAAD(accountID, serverID))
	if err != nil {
		return mcpoauth.StoredToken{}, ErrInvalidCiphertext
	}
	defer zeroBytes(plain)

	var tok mcpoauth.StoredToken
	if err := json.Unmarshal(plain, &tok); err != nil {
		return mcpoauth.StoredToken{}, ErrInvalidCiphertext
	}
	return tok, nil
}

// TokenVaultConfig configures a TokenVault.
type TokenVaultConfig struct {
	Repo           ConnectionRepo
	KeyWrapper     vault.KeyWrapper
	HTTPClient     *http.Client // optional override for tests; otherwise SSRF-guarded client from EndpointPolicy
	EndpointPolicy EndpointPolicy
	Clock          ports.Clock
	Bus            ports.Bus
	CardPoster     mcpoauth.SignInCardPoster
	Logger         *slog.Logger
	Tracer         trace.Tracer
	RefreshSkew    time.Duration
	RefreshTimeout time.Duration
	Scrubber       *SecretScrubber
}

type flightKey struct {
	accountID string
	serverID  string
}

type flightCall struct {
	done chan struct{}
	tok  *mcpoauth.StoredToken
	err  error
}

// TokenVault manages KMS envelope-encrypted OAuth tokens in
// mcp_gateway_connections with single-flight per-(account, server) refresh.
type TokenVault struct {
	repo           ConnectionRepo
	cipher         *TokenEnvelopeCipher
	httpClient     *http.Client
	endpointPolicy EndpointPolicy
	clock          ports.Clock
	bus            ports.Bus
	cardPoster     mcpoauth.SignInCardPoster
	logger         *slog.Logger
	tracer         trace.Tracer
	refreshSkew    time.Duration
	refreshTimeout time.Duration
	scrubber       *SecretScrubber

	mu       sync.Mutex
	flights  map[flightKey]*flightCall
	eventSeq atomic.Int64
}

// NewTokenVault constructs a TokenVault backed by KMS envelope encryption.
func NewTokenVault(cfg TokenVaultConfig) (*TokenVault, error) {
	if cfg.Repo == nil {
		return nil, fmt.Errorf("%w: connection repo is required", ports.ErrInvalidInput)
	}
	if cfg.KeyWrapper == nil {
		return nil, ErrVaultUnconfigured
	}
	envCipher, err := NewTokenEnvelopeCipher(cfg.KeyWrapper)
	if err != nil {
		return nil, err
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	skew := cfg.RefreshSkew
	if skew <= 0 {
		skew = mcpoauth.DefaultRefreshSkew
	}
	timeout := cfg.RefreshTimeout
	if timeout <= 0 {
		timeout = mcpoauth.DefaultRefreshTimeout
	}
	tr := cfg.Tracer
	if tr == nil {
		tr = otel.Tracer("github.com/hugo-ai/hugo/internal/cloud/mcpgateway")
	}
	scrubber := cfg.Scrubber
	if scrubber == nil {
		scrubber = NewSecretScrubber()
	}
	return &TokenVault{
		repo:           cfg.Repo,
		cipher:         envCipher,
		httpClient:     cfg.HTTPClient,
		endpointPolicy: cfg.EndpointPolicy,
		clock:          clk,
		bus:            cfg.Bus,
		cardPoster:     cfg.CardPoster,
		logger:         cfg.Logger,
		tracer:         tr,
		refreshSkew:    skew,
		refreshTimeout: timeout,
		scrubber:       scrubber,
		flights:        make(map[flightKey]*flightCall),
	}, nil
}

// SaveToken envelope-encrypts tok under KMS and persists the connection row in
// mcp_gateway_connections for the caller's account.
func (v *TokenVault) SaveToken(ctx context.Context, serverID string, tok mcpoauth.StoredToken) (mcpskills.MCPGatewayConnection, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return mcpskills.MCPGatewayConnection{}, err
	}
	serverID = strings.TrimSpace(serverID)
	if serverID == "" {
		return mcpskills.MCPGatewayConnection{}, fmt.Errorf("%w: server_id is required", ports.ErrInvalidInput)
	}
	if !tok.Revoked && strings.TrimSpace(tok.AccessToken) == "" {
		return mcpskills.MCPGatewayConnection{}, fmt.Errorf("%w: access_token is required", ports.ErrInvalidInput)
	}

	v.registerTokenSecrets(&tok)

	connID := mcpskills.NewULID()
	var prevGen int64
	if existing, err := v.repo.GetByServerID(ctx, serverID); err == nil {
		if existing.ID != "" {
			connID = existing.ID
		}
		if len(existing.TokenCiphertext) > 0 {
			if prevTok, decErr := v.cipher.Open(ctx, accountID, serverID, existing.TokenCiphertext); decErr == nil {
				prevGen = prevTok.Generation
			}
		}
	} else if !errors.Is(err, ports.ErrNotFound) {
		return mcpskills.MCPGatewayConnection{}, err
	}

	if tok.Generation <= prevGen {
		tok.Generation = prevGen + 1
	}
	if tok.IssuedAt.IsZero() {
		tok.IssuedAt = v.clock.Now().UTC()
	}

	ciphertext, err := v.cipher.Seal(ctx, accountID, serverID, tok)
	if err != nil {
		return mcpskills.MCPGatewayConnection{}, err
	}

	status := StatusConnected
	if tok.Revoked {
		status = StatusRevoked
	} else if tok.IsExpired(v.clock.Now().UTC(), 0) {
		status = StatusExpired
	}

	var expiresAt *time.Time
	if !tok.ExpiresAt.IsZero() {
		exp := tok.ExpiresAt.UTC()
		expiresAt = &exp
	}

	conn := mcpskills.MCPGatewayConnection{
		ID:              connID,
		AccountID:       accountID,
		ServerID:        serverID,
		TokenCiphertext: ciphertext,
		ExpiresAt:       expiresAt,
		Status:          status,
	}
	if err := v.repo.Put(ctx, conn); err != nil {
		return mcpskills.MCPGatewayConnection{}, err
	}

	v.logEvent(ctx, slog.LevelInfo, accountID, "", "", "token_saved",
		slog.String("server_id", serverID),
		slog.String("status", status),
		slog.Int64("generation", tok.Generation),
	)

	conn.TokenCiphertext = nil
	return conn, nil
}

// LoadToken reads and decrypts the OAuth token for serverID in the caller's account.
func (v *TokenVault) LoadToken(ctx context.Context, serverID string) (*mcpoauth.StoredToken, mcpskills.MCPGatewayConnection, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, mcpskills.MCPGatewayConnection{}, err
	}
	serverID = strings.TrimSpace(serverID)
	if serverID == "" {
		return nil, mcpskills.MCPGatewayConnection{}, fmt.Errorf("%w: server_id is required", ports.ErrInvalidInput)
	}
	conn, err := v.repo.GetByServerID(ctx, serverID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return nil, mcpskills.MCPGatewayConnection{}, ErrTokenNotFound
		}
		return nil, mcpskills.MCPGatewayConnection{}, err
	}
	if conn.AccountID != "" && conn.AccountID != accountID {
		return nil, mcpskills.MCPGatewayConnection{}, ErrTokenNotFound
	}
	tok, err := v.cipher.Open(ctx, accountID, serverID, conn.TokenCiphertext)
	if err != nil {
		return nil, mcpskills.MCPGatewayConnection{}, err
	}
	v.registerTokenSecrets(&tok)
	safeConn := conn
	safeConn.TokenCiphertext = nil
	return &tok, safeConn, nil
}

// GetConnectionStatus returns safe connection metadata (never ciphertext or tokens).
func (v *TokenVault) GetConnectionStatus(ctx context.Context, serverID string) (ConnectionStatus, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return ConnectionStatus{}, err
	}
	conn, err := v.repo.GetByServerID(ctx, strings.TrimSpace(serverID))
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return ConnectionStatus{}, ErrTokenNotFound
		}
		return ConnectionStatus{}, err
	}
	if conn.AccountID != "" && conn.AccountID != accountID {
		return ConnectionStatus{}, ErrTokenNotFound
	}
	return ConnectionStatus{
		ID:        conn.ID,
		AccountID: conn.AccountID,
		ServerID:  conn.ServerID,
		Status:    conn.Status,
		ExpiresAt: conn.ExpiresAt,
		HasToken:  len(conn.TokenCiphertext) > 0 && conn.Status != StatusRevoked,
	}, nil
}

// EnsureValidToken returns a usable access token for req, triggering a
// single-flight OAuth 2.1 refresh if the stored token is expired or within the
// proactive refresh skew window.
func (v *TokenVault) EnsureValidToken(ctx context.Context, req mcpoauth.TokenRequest) (*mcpoauth.StoredToken, error) {
	ctx, err := ensureAccountContext(ctx, req.AccountID)
	if err != nil {
		return nil, err
	}
	tok, _, err := v.LoadToken(ctx, req.ServerID)
	if err != nil {
		return nil, err
	}
	if tok.Revoked {
		return nil, ErrTokenRevoked
	}
	if tok.Usable(v.clock.Now().UTC(), v.refreshSkew) {
		return cloneStoredToken(tok), nil
	}
	return v.singleFlightRefresh(ctx, req, "")
}

// ForceRefresh refreshes the OAuth token after an upstream 401 response.
// If another concurrent goroutine or replica already rotated the token away
// from rejectedAccessToken, the fresh token is returned without a duplicate
// OAuth token-endpoint round-trip.
func (v *TokenVault) ForceRefresh(ctx context.Context, req mcpoauth.TokenRequest, rejectedAccessToken string) (*mcpoauth.StoredToken, error) {
	ctx, err := ensureAccountContext(ctx, req.AccountID)
	if err != nil {
		return nil, err
	}
	return v.singleFlightRefresh(ctx, req, strings.TrimSpace(rejectedAccessToken))
}

func (v *TokenVault) singleFlightRefresh(ctx context.Context, req mcpoauth.TokenRequest, rejectedAccessToken string) (*mcpoauth.StoredToken, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	serverID := strings.TrimSpace(req.ServerID)
	if serverID == "" {
		return nil, fmt.Errorf("%w: server_id is required", ports.ErrInvalidInput)
	}
	req.AccountID = accountID
	req.ServerID = serverID

	key := flightKey{accountID: accountID, serverID: serverID}
	v.mu.Lock()
	if existing, ok := v.flights[key]; ok {
		v.mu.Unlock()
		select {
		case <-existing.done:
			if existing.err != nil {
				return nil, existing.err
			}
			return cloneStoredToken(existing.tok), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	call := &flightCall{done: make(chan struct{})}
	v.flights[key] = call
	v.mu.Unlock()

	defer func() {
		v.mu.Lock()
		delete(v.flights, key)
		v.mu.Unlock()
		close(call.done)
	}()

	// Detach refresh execution from any single caller's cancellation while
	// bounding total refresh duration, so concurrent waiters aren't aborted
	// if only the leader cancels.
	refreshCtx, cancel := context.WithTimeout(ports.WithAccount(context.Background(), accountID), v.refreshTimeout)
	defer cancel()

	tok, refreshErr := v.doRefresh(refreshCtx, req, rejectedAccessToken)
	call.tok = tok
	call.err = refreshErr

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if refreshErr != nil {
		return nil, refreshErr
	}
	return cloneStoredToken(tok), nil
}

func (v *TokenVault) doRefresh(ctx context.Context, req mcpoauth.TokenRequest, rejectedAccessToken string) (*mcpoauth.StoredToken, error) {
	ctx, span := v.tracer.Start(ctx, "mcpgateway.vault.refresh",
		trace.WithAttributes(attribute.String("placement", string(registry.RunsOnGateway))),
	)
	defer span.End()

	// Re-read persisted state under flight ownership so multi-replica refreshes
	// observe an already-rotated token without issuing a duplicate grant.
	current, conn, err := v.LoadToken(ctx, req.ServerID)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "load_failed")
		return nil, err
	}
	if current.Revoked {
		return nil, ErrTokenRevoked
	}
	now := v.clock.Now().UTC()
	if current.Usable(now, v.refreshSkew) && (rejectedAccessToken == "" || current.AccessToken != rejectedAccessToken) {
		span.SetStatus(codes.Ok, "already_refreshed")
		return current, nil
	}

	if strings.TrimSpace(current.RefreshToken) == "" || strings.TrimSpace(current.TokenEndpoint) == "" {
		v.handleRefreshFailure(ctx, req, conn, current, "missing_refresh_token")
		span.SetStatus(codes.Error, "missing_refresh_token")
		return nil, fmt.Errorf("%w: refresh token or token endpoint unavailable", ErrRefreshFailed)
	}

	_, allowPrivate, err := v.endpointPolicy.ValidateURL(req.AccountID, current.TokenEndpoint, false)
	if err != nil {
		v.handleRefreshFailure(ctx, req, conn, current, "ssrf_blocked")
		span.SetStatus(codes.Error, "ssrf_blocked")
		return nil, fmt.Errorf("%w: %v", ErrRefreshFailed, err)
	}

	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", current.RefreshToken)
	if strings.TrimSpace(current.Resource) != "" {
		form.Set("resource", current.Resource)
	}
	if strings.TrimSpace(current.Scope) != "" {
		form.Set("scope", current.Scope)
	}

	authMethod := strings.ToLower(strings.TrimSpace(current.TokenEndpointAuthMethod))
	if authMethod == "" {
		if current.ClientSecret != "" {
			authMethod = "client_secret_basic"
		} else {
			authMethod = "none"
		}
	}
	if authMethod == "client_secret_post" || authMethod == "none" {
		if current.ClientID != "" {
			form.Set("client_id", current.ClientID)
		}
		if authMethod == "client_secret_post" && current.ClientSecret != "" {
			form.Set("client_secret", current.ClientSecret)
		}
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, current.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		v.handleRefreshFailure(ctx, req, conn, current, "build_request_failed")
		return nil, fmt.Errorf("%w: build refresh request failed", ErrRefreshFailed)
	}
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	httpReq.Header.Set("Accept", "application/json")
	if authMethod == "client_secret_basic" && current.ClientID != "" {
		httpReq.SetBasicAuth(current.ClientID, current.ClientSecret)
	}

	client := v.httpClient
	if client == nil {
		safeClient := v.endpointPolicy.HTTPClient(v.refreshTimeout, allowPrivate)
		// Never follow redirects on OAuth token refresh POSTs so refresh_token
		// and client_secret cannot be forwarded to another origin.
		safeClient.CheckRedirect = func(*http.Request, []*http.Request) error {
			return fmt.Errorf("%w: redirects forbidden on oauth token endpoint", ErrSSRFBlocked)
		}
		client = safeClient
	}

	resp, err := client.Do(httpReq)
	if err != nil {
		v.handleRefreshFailure(ctx, req, conn, current, "transport_error")
		span.SetStatus(codes.Error, "transport_error")
		return nil, fmt.Errorf("%w: token endpoint unreachable", ErrRefreshFailed)
	}
	defer func() { _ = resp.Body.Close() }()

	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, maxRefreshBodyBytes+1))
	if err != nil || len(rawBody) > maxRefreshBodyBytes {
		v.handleRefreshFailure(ctx, req, conn, current, "response_read_error")
		return nil, fmt.Errorf("%w: token endpoint response unreadable", ErrRefreshFailed)
	}
	defer zeroBytes(rawBody)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errCode := extractSafeOAuthErrorCode(rawBody)
		v.handleRefreshFailure(ctx, req, conn, current, errCode)
		span.SetStatus(codes.Error, "oauth_error")
		return nil, fmt.Errorf("%w: token endpoint returned status %d (%s)", ErrRefreshFailed, resp.StatusCode, errCode)
	}

	var parsed struct {
		AccessToken  string `json:"access_token"`
		TokenType    string `json:"token_type"`
		ExpiresIn    int64  `json:"expires_in"`
		RefreshToken string `json:"refresh_token"`
		Scope        string `json:"scope"`
	}
	if err := json.Unmarshal(rawBody, &parsed); err != nil || strings.TrimSpace(parsed.AccessToken) == "" {
		v.handleRefreshFailure(ctx, req, conn, current, "invalid_token_response")
		return nil, fmt.Errorf("%w: invalid token response payload", ErrRefreshFailed)
	}

	updated := *current
	updated.AccessToken = strings.TrimSpace(parsed.AccessToken)
	if strings.TrimSpace(parsed.TokenType) != "" {
		updated.TokenType = strings.TrimSpace(parsed.TokenType)
	}
	if strings.TrimSpace(parsed.RefreshToken) != "" {
		updated.RefreshToken = strings.TrimSpace(parsed.RefreshToken)
	}
	if strings.TrimSpace(parsed.Scope) != "" {
		updated.Scope = strings.TrimSpace(parsed.Scope)
	}
	updated.IssuedAt = v.clock.Now().UTC()
	if parsed.ExpiresIn > 0 {
		updated.ExpiresAt = updated.IssuedAt.Add(time.Duration(parsed.ExpiresIn) * time.Second)
	} else {
		updated.ExpiresAt = time.Time{}
	}
	updated.SignInCardPosted = false
	updated.Revoked = false
	updated.Generation = current.Generation + 1

	if _, err := v.SaveToken(ctx, req.ServerID, updated); err != nil {
		return nil, err
	}
	v.logEvent(ctx, slog.LevelInfo, req.AccountID, "", "", "token_refreshed",
		slog.String("server_id", req.ServerID),
		slog.Int64("generation", updated.Generation),
	)
	span.SetStatus(codes.Ok, "refreshed")
	return &updated, nil
}

func (v *TokenVault) handleRefreshFailure(ctx context.Context, req mcpoauth.TokenRequest, conn mcpskills.MCPGatewayConnection, current *mcpoauth.StoredToken, reason string) {
	alreadyNotified := current != nil && current.SignInCardPosted
	if current != nil {
		failedTok := *current
		failedTok.SignInCardPosted = true
		if ct, err := v.cipher.Seal(ctx, req.AccountID, req.ServerID, failedTok); err == nil {
			connID := conn.ID
			if connID == "" {
				connID = mcpskills.NewULID()
			}
			_ = v.repo.Put(ctx, mcpskills.MCPGatewayConnection{
				ID:              connID,
				AccountID:       req.AccountID,
				ServerID:        req.ServerID,
				TokenCiphertext: ct,
				ExpiresAt:       conn.ExpiresAt,
				Status:          StatusAuthRequired,
			})
		}
	}

	v.logEvent(ctx, slog.LevelWarn, req.AccountID, "", "", "refresh_failed",
		slog.String("server_id", req.ServerID),
		slog.String("reason", reason),
	)

	if alreadyNotified {
		return
	}

	now := v.clock.Now().UTC()
	if v.bus != nil {
		env := gen.EventEnvelope{
			Type:      mcpoauth.EventTopicMCPReconnectNeeded,
			AccountID: req.AccountID,
			DeviceID:  "hugo-cloud",
			Seq:       v.eventSeq.Add(1),
			Fence:     0,
			At:        now,
		}
		ev := gen.McpReconnectNeededEvent{
			ServerID: req.ServerID,
			State:    "auth_expired",
			Name:     req.ServerName,
			Reason:   "refresh_failed",
		}
		if payload, err := gen.EncodeEventEnvelope(env, ev); err == nil {
			_ = v.bus.Publish(ctx, mcpoauth.EventTopicMCPReconnectNeeded, payload)
		}
	}
	if v.cardPoster != nil {
		_ = v.cardPoster.PostSignInCard(ctx, mcpoauth.SignInCard{
			AccountID:  req.AccountID,
			ServerID:   req.ServerID,
			ServerName: req.ServerName,
			Placement:  registry.RunsOnGateway,
			Action:     "sign_in",
			State:      "auth_expired",
			Reason:     "refresh_failed",
			CreatedAt:  now,
		})
	}
}

// Revoke revokes the OAuth connection (best-effort RFC 7009 call) and overwrites
// the stored ciphertext with a revoked tombstone containing no token material.
func (v *TokenVault) Revoke(ctx context.Context, req mcpoauth.TokenRequest) error {
	ctx, err := ensureAccountContext(ctx, req.AccountID)
	if err != nil {
		return err
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	tok, _, err := v.LoadToken(ctx, req.ServerID)
	if err != nil {
		if errors.Is(err, ErrTokenNotFound) {
			return nil
		}
		return err
	}

	if strings.TrimSpace(tok.RevocationEndpoint) != "" {
		if _, allowPrivate, vErr := v.endpointPolicy.ValidateURL(accountID, tok.RevocationEndpoint, false); vErr == nil {
			client := v.httpClient
			if client == nil {
				client = v.endpointPolicy.HTTPClient(v.refreshTimeout, allowPrivate)
			}
			for _, pair := range []struct{ hint, val string }{
				{"refresh_token", tok.RefreshToken},
				{"access_token", tok.AccessToken},
			} {
				if strings.TrimSpace(pair.val) == "" {
					continue
				}
				form := url.Values{}
				form.Set("token", pair.val)
				form.Set("token_type_hint", pair.hint)
				if tok.ClientID != "" {
					form.Set("client_id", tok.ClientID)
				}
				httpReq, rErr := http.NewRequestWithContext(ctx, http.MethodPost, tok.RevocationEndpoint, strings.NewReader(form.Encode()))
				if rErr == nil {
					httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
					if tok.ClientID != "" && tok.ClientSecret != "" {
						httpReq.SetBasicAuth(tok.ClientID, tok.ClientSecret)
					}
					if resp, doErr := client.Do(httpReq); doErr == nil {
						_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxRevokeBodyBytes))
						_ = resp.Body.Close()
					}
				}
			}
		}
	}

	tombstone := mcpoauth.StoredToken{
		ClientID:   tok.ClientID,
		Issuer:     tok.Issuer,
		Resource:   tok.Resource,
		Revoked:    true,
		Generation: tok.Generation + 1,
		IssuedAt:   v.clock.Now().UTC(),
	}
	_, err = v.SaveToken(ctx, req.ServerID, tombstone)
	return err
}

func (v *TokenVault) registerTokenSecrets(tok *mcpoauth.StoredToken) {
	if v == nil || v.scrubber == nil || tok == nil {
		return
	}
	v.scrubber.Register(tok.AccessToken)
	v.scrubber.Register(tok.RefreshToken)
	v.scrubber.Register(tok.ClientSecret)
}

func (v *TokenVault) logEvent(ctx context.Context, level slog.Level, accountID, botID, runID, outcome string, extra ...slog.Attr) {
	if v == nil || v.logger == nil {
		return
	}
	attrs := make([]slog.Attr, 0, 4+len(extra))
	attrs = append(attrs,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	)
	attrs = append(attrs, extra...)
	v.logger.LogAttrs(ctx, level, LogEvent, attrs...)
}

func extractSafeOAuthErrorCode(body []byte) string {
	var parsed struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(body, &parsed); err == nil {
		code := strings.TrimSpace(parsed.Error)
		if code != "" && len(code) <= 64 {
			ok := true
			for _, r := range code {
				if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-') {
					ok = false
					break
				}
			}
			if ok {
				return code
			}
		}
	}
	return "refresh_failed"
}

func cloneStoredToken(t *mcpoauth.StoredToken) *mcpoauth.StoredToken {
	if t == nil {
		return nil
	}
	cp := *t
	return &cp
}

func ensureAccountContext(ctx context.Context, accountID string) (context.Context, error) {
	if existing, err := ports.RequireAccount(ctx); err == nil {
		if trimmed := strings.TrimSpace(accountID); trimmed != "" && trimmed != existing {
			return ctx, ports.ErrNotFound
		}
		return ctx, nil
	}
	if trimmed := strings.TrimSpace(accountID); trimmed != "" {
		return ports.WithAccount(ctx, trimmed), nil
	}
	return ctx, ports.ErrMissingAccount
}

func zeroBytes(b []byte) {
	clear(b)
}

// MemoryConnectionRepo is a concurrency-safe, tenant-isolated in-memory
// ConnectionRepo for tests and no-database local runs.
type MemoryConnectionRepo struct {
	mu   sync.RWMutex
	rows map[string]map[string]mcpskills.MCPGatewayConnection // accountID -> connID -> row
}

// NewMemoryConnectionRepo returns an empty MemoryConnectionRepo.
func NewMemoryConnectionRepo() *MemoryConnectionRepo {
	return &MemoryConnectionRepo{
		rows: make(map[string]map[string]mcpskills.MCPGatewayConnection),
	}
}

var _ ConnectionRepo = (*MemoryConnectionRepo)(nil)

func (r *MemoryConnectionRepo) Get(ctx context.Context, id string) (mcpskills.MCPGatewayConnection, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return mcpskills.MCPGatewayConnection{}, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	acctRows := r.rows[accountID]
	row, ok := acctRows[id]
	if !ok {
		return mcpskills.MCPGatewayConnection{}, ports.ErrNotFound
	}
	return cloneConn(row), nil
}

func (r *MemoryConnectionRepo) GetByServerID(ctx context.Context, serverID string) (mcpskills.MCPGatewayConnection, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return mcpskills.MCPGatewayConnection{}, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, row := range r.rows[accountID] {
		if row.ServerID == serverID {
			return cloneConn(row), nil
		}
	}
	return mcpskills.MCPGatewayConnection{}, ports.ErrNotFound
}

func (r *MemoryConnectionRepo) Put(ctx context.Context, entity mcpskills.MCPGatewayConnection) error {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if entity.AccountID != "" && entity.AccountID != accountID {
		return ports.ErrConflict
	}
	entity.AccountID = accountID
	if entity.ID == "" {
		entity.ID = mcpskills.NewULID()
	}
	if strings.TrimSpace(entity.ServerID) == "" {
		return fmt.Errorf("%w: server_id is required", ports.ErrInvalidInput)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.rows[accountID] == nil {
		r.rows[accountID] = make(map[string]mcpskills.MCPGatewayConnection)
	}
	// Preserve unique (account_id, server_id) constraint.
	for id, existing := range r.rows[accountID] {
		if existing.ServerID == entity.ServerID && id != entity.ID {
			delete(r.rows[accountID], id)
		}
	}
	r.rows[accountID][entity.ID] = cloneConn(entity)
	return nil
}

func (r *MemoryConnectionRepo) Delete(ctx context.Context, id string) error {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	acctRows := r.rows[accountID]
	if _, ok := acctRows[id]; !ok {
		return ports.ErrNotFound
	}
	delete(acctRows, id)
	return nil
}

func (r *MemoryConnectionRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[mcpskills.MCPGatewayConnection], error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Page[mcpskills.MCPGatewayConnection]{}, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	acctRows := r.rows[accountID]
	all := make([]mcpskills.MCPGatewayConnection, 0, len(acctRows))
	for _, row := range acctRows {
		all = append(all, cloneConn(row))
	}
	sort.Slice(all, func(i, j int) bool { return all[i].ID < all[j].ID })
	limit := opts.NormalizeLimit()
	start := 0
	if opts.Cursor != "" {
		for i, row := range all {
			if row.ID > opts.Cursor {
				start = i
				break
			}
			start = len(all)
		}
	}
	end := min(start+limit, len(all))
	var next string
	if end < len(all) {
		next = all[end-1].ID
	}
	return ports.Page[mcpskills.MCPGatewayConnection]{
		Items:      all[start:end],
		NextCursor: next,
	}, nil
}

func cloneConn(c mcpskills.MCPGatewayConnection) mcpskills.MCPGatewayConnection {
	cp := c
	if c.TokenCiphertext != nil {
		cp.TokenCiphertext = bytes.Clone(c.TokenCiphertext)
	}
	if c.ExpiresAt != nil {
		t := *c.ExpiresAt
		cp.ExpiresAt = &t
	}
	return cp
}

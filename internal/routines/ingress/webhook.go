// Package ingress implements HUGO's cloud routine ingress HTTP handlers for:
//   - GET  /api/v1/routines/{routineId}/webhook         (getRoutineWebhook)
//   - POST /api/v1/routines/{routineId}/webhook:rotate  (rotateRoutineWebhook)
//   - POST /api/v1/hooks/{endpointId}                   (receiveWebhook)
//   - POST /api/v1/inbound-email                        (receiveInboundEmail)
//
// Webhook and inbound email payloads are verified via constant-time HMAC-SHA256
// (`X-Hugo-Signature`) or `ports.InboundMailVerifier`, bounded to 1 MiB, stored
// as content-addressed blobs, deduplicated across retries, wrapped as untrusted
// input (DOMAIN-FLOWS.md F2), and dispatched through `internal/routines/cloud`.
package ingress

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/lease"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/routines/cloud"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	storebots "github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	storeroutines "github.com/hugo-ai/hugo/internal/store/routines"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log event name for RTN-WEBHOOK.
	LogEvent = "rtn.rtn_webhook"

	// HeaderSignature is the canonical HMAC-SHA256 signature header for webhooks
	// and inbound email ingress.
	HeaderSignature = "X-Hugo-Signature"

	// HeaderDelivery is an optional sender-supplied delivery idempotency header.
	HeaderDelivery = "X-Hugo-Delivery"

	// SignaturePrefix is the required algorithm prefix in X-Hugo-Signature.
	SignaturePrefix = "sha256="

	// MaxBodyBytes is the hard 1 MiB body limit for webhook and inbound email
	// requests (docs/spec/DESIGN.md §14, internal/routines/fire.MaxWebhookBodyBytes).
	MaxBodyBytes int64 = fire.MaxWebhookBodyBytes

	// DefaultBaseURL is the fallback public ingress base URL used when building
	// webhook endpoint URIs if Config.BaseURL and r.Host are both empty.
	DefaultBaseURL = "https://hugo.localtest.me"

	// DefaultUnverifiedRateLimit is the default per-endpoint unverified request
	// limit per window before returning HTTP 429 RATE_LIMITED.
	DefaultUnverifiedRateLimit = 10

	// DefaultUnverifiedRateWindow is the default token refill window for
	// unverified per-endpoint rate limiting.
	DefaultUnverifiedRateWindow = time.Minute

	// DefaultDedupeTTL is the retention period for cross-minute delivery
	// deduplication receipts.
	DefaultDedupeTTL = 24 * time.Hour

	// DefaultRotateIdempotencyTTL bounds Idempotency-Key replay caching on
	// webhook rotation requests.
	DefaultRotateIdempotencyTTL = 10 * time.Minute

	defaultMaxDedupeEntries   = 8192
	defaultMaxRotateEntries   = 4096
	defaultMaxInlineBodyBytes = 64 * 1024
	webhookSecretByteLen      = 32
	webhookSecretPrefix       = "whsec_"
	sealedSecretVersionPrefix = "v1:"
	envWebhookSealingKey      = "HUGO_WEBHOOK_SEALING_KEY"
	secretWebhookSealingKey   = "WEBHOOK_SEALING_KEY"
	secretKMSKeyData          = "KMS_KEY_DATA"
	secretSessionSigningKey   = "SESSION_SIGNING_KEY"
	envInboundMailSecret      = "MAIL_INBOUND_SECRET"
	envBaseURL                = "HUGO_BASE_URL"
	envPublicBaseURL          = "HUGO_PUBLIC_BASE_URL"
	sealerHKDFSalt            = "hugo:rtn_webhook:sealer:salt:v1"
	sealerPurposeDirect       = "hugo:rtn_webhook:sealing_key:v1"
	sealerPurposeFromKMS      = "hugo:rtn_webhook:sealing_key_from_kms:v1"
	sealerPurposeFromSession  = "hugo:rtn_webhook:sealing_key_from_session:v1"
)

// ErrNotSealed indicates a stored secret_hash value is not in the v1 sealed
// envelope format produced by SecretSealer.
var ErrNotSealed = errors.New("routines/ingress: secret_hash is not a sealed v1 envelope")

// ErrSecretCorrupt indicates a sealed secret envelope failed integrity/AAD
// authentication or decoding.
var ErrSecretCorrupt = errors.New("routines/ingress: sealed secret integrity check failed")

// --- Narrow port/store interfaces (zero GORM imports in this package) ---

// RoutineStore loads tenant-scoped routines.
type RoutineStore interface {
	Get(ctx context.Context, id string) (storeroutines.Routine, error)
	List(ctx context.Context, opts ports.ListOpts) (ports.Page[storeroutines.Routine], error)
}

// TriggerStore lists tenant-scoped routine triggers.
type TriggerStore interface {
	List(ctx context.Context, opts ports.ListOpts) (ports.Page[storeroutines.RoutineTrigger], error)
}

// WebhookEndpointStore persists tenant-scoped webhook_endpoints rows.
type WebhookEndpointStore interface {
	ports.WebhookEndpointRepo[storeroutines.WebhookEndpoint]
}

type webhookEndpointByRoutine interface {
	GetByRoutine(ctx context.Context, routineID string) (storeroutines.WebhookEndpoint, error)
}

// EndpointLookup resolves a public webhook endpoint ID to its tenant-owned
// WebhookEndpoint record without relying on caller authentication headers.
type EndpointLookup interface {
	LookupEndpoint(ctx context.Context, endpointID string) (storeroutines.WebhookEndpoint, error)
}

// EndpointLookupFunc adapts a function to EndpointLookup.
type EndpointLookupFunc func(ctx context.Context, endpointID string) (storeroutines.WebhookEndpoint, error)

// LookupEndpoint calls f(ctx, endpointID).
func (f EndpointLookupFunc) LookupEndpoint(ctx context.Context, endpointID string) (storeroutines.WebhookEndpoint, error) {
	if f == nil {
		return storeroutines.WebhookEndpoint{}, ports.ErrNotFound
	}
	return f(ctx, endpointID)
}

// FireDispatcher claims and dispatches routine fires through the cloud
// routine dispatcher. Satisfied directly by *cloud.Dispatcher.
type FireDispatcher interface {
	Fire(ctx context.Context, req cloud.DispatchRequest) (cloud.DispatchResult, error)
}

// FireDispatcherFunc adapts a function to FireDispatcher.
type FireDispatcherFunc func(ctx context.Context, req cloud.DispatchRequest) (cloud.DispatchResult, error)

// Fire calls f(ctx, req).
func (f FireDispatcherFunc) Fire(ctx context.Context, req cloud.DispatchRequest) (cloud.DispatchResult, error) {
	if f == nil {
		return cloud.DispatchResult{}, ports.ErrProviderUnavailable
	}
	return f(ctx, req)
}

// SecretResolver optionally resolves a plaintext HMAC secret for a webhook
// endpoint whose secret_hash was seeded externally rather than sealed by
// SecretSealer.
type SecretResolver interface {
	ResolveSecret(ctx context.Context, ep storeroutines.WebhookEndpoint) (string, error)
}

// SecretResolverFunc adapts a function to SecretResolver.
type SecretResolverFunc func(ctx context.Context, ep storeroutines.WebhookEndpoint) (string, error)

// ResolveSecret calls f(ctx, ep).
func (f SecretResolverFunc) ResolveSecret(ctx context.Context, ep storeroutines.WebhookEndpoint) (string, error) {
	if f == nil {
		return "", ports.ErrNotFound
	}
	return f(ctx, ep)
}

// BlobMetaStore optionally records relational blob metadata rows alongside
// object-storage writes. Satisfied by *devices.BlobMetaRepo.
type BlobMetaStore interface {
	Put(ctx context.Context, item devices.Blob) error
}

type blobMetaPutIfAbsent interface {
	PutIfAbsent(ctx context.Context, item devices.Blob) (bool, error)
}

// UntrustedIngressPayload is the JSON payload carried inside
// `cloud.DispatchRequest.Payload` (and thus `routine.fire` commands) for
// webhook and inbound email triggers. Every field is explicitly marked
// untrusted (`taint.SourceWebhook` / `taint.SourceEmail`) per DOMAIN-FLOWS.md F2.
type UntrustedIngressPayload struct {
	Kind              string       `json:"kind"`
	Source            taint.Source `json:"source"`
	Untrusted         bool         `json:"untrusted"`
	TaintRequired     bool         `json:"taint_required"`
	EventID           string       `json:"event_id"`
	BlobSHA           string       `json:"blob_sha"`
	ContentType       string       `json:"content_type,omitempty"`
	EndpointID        string       `json:"endpoint_id,omitempty"`
	InboundEmailID    string       `json:"inbound_email_id,omitempty"`
	From              string       `json:"from,omitempty"`
	To                string       `json:"to,omitempty"`
	Subject           string       `json:"subject,omitempty"`
	ProviderTimestamp *time.Time   `json:"provider_timestamp,omitempty"`
	AttachmentSHAs    []string     `json:"attachment_shas,omitempty"`
	WrappedContent    string       `json:"wrapped_content"`
	Truncated         bool         `json:"truncated,omitempty"`
}

// deliveryReceipt caches the result of a verified webhook or email delivery so
// cross-minute retries with the same event_id return idempotent duplicate
// receipts without dispatching a second run.
type deliveryReceipt struct {
	ID             string    `json:"id"`
	RoutineID      string    `json:"routine_id,omitempty"`
	BotID          string    `json:"bot_id,omitempty"`
	EventID        string    `json:"event_id"`
	FireID         string    `json:"fire_id,omitempty"`
	FireIDs        []string  `json:"fire_ids,omitempty"`
	BlobSHA        string    `json:"blob_sha"`
	AttachmentSHAs []string  `json:"attachment_shas,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
}

// --- SecretSealer (AES-256-GCM bound to tenant + endpoint + routine AAD) ---

// SecretSealer seals webhook HMAC signing secrets into `webhook_endpoints.secret_hash`
// (`v1:<sha256_hex>:<base64url(nonce||ciphertext)>`) so secrets are never stored
// in plaintext yet can be recovered for HMAC-SHA256 signature verification.
type SecretSealer struct {
	aead          cipher.AEAD
	fallbackAEADs []cipher.AEAD
}

// NewSecretSealer derives a 32-byte AES-256-GCM key from masterKey via HKDF-SHA256.
// When masterKey is empty, a fresh cryptographically random 32-byte key is generated.
func NewSecretSealer(masterKey []byte) (*SecretSealer, error) {
	return newSecretSealerWithPurpose(masterKey, sealerPurposeDirect)
}

func newSecretSealerWithPurpose(masterKey []byte, purpose string) (*SecretSealer, error) {
	aead, err := deriveSealerAEAD(masterKey, purpose)
	if err != nil {
		return nil, err
	}
	return &SecretSealer{aead: aead}, nil
}

func newSecretSealerFromKeyRing(rawMaterial, purpose string) (*SecretSealer, error) {
	trimmed := strings.TrimSpace(rawMaterial)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: empty sealing key material", ports.ErrInvalidInput)
	}
	entries := parseSealerKeyMaterial(trimmed)
	if len(entries) == 0 {
		return nil, fmt.Errorf("%w: empty sealing key material", ports.ErrInvalidInput)
	}
	primary, err := deriveSealerAEAD(entries[0], purpose)
	if err != nil {
		return nil, err
	}
	fallbacks := make([]cipher.AEAD, 0, len(entries)-1)
	for _, entry := range entries[1:] {
		fb, fbErr := deriveSealerAEAD(entry, purpose)
		if fbErr != nil {
			return nil, fbErr
		}
		fallbacks = append(fallbacks, fb)
	}
	return &SecretSealer{
		aead:          primary,
		fallbackAEADs: fallbacks,
	}, nil
}

func parseSealerKeyMaterial(trimmed string) [][]byte {
	// Never split PEM blocks or multi-line secrets (such as PKCS#8 private keys
	// whose base64 body contains '=' padding before -----END PRIVATE KEY-----).
	if strings.ContainsAny(trimmed, "\r\n") || strings.Contains(trimmed, "-----BEGIN ") {
		return [][]byte{[]byte(trimmed)}
	}

	raw := trimmed
	explicitKeyring := false
	if strings.HasPrefix(raw, "keyring:") {
		explicitKeyring = true
		raw = strings.TrimSpace(strings.TrimPrefix(raw, "keyring:"))
		if raw == "" {
			return [][]byte{[]byte(trimmed)}
		}
	}

	// Only parse `ver=material` ring syntax when explicitly prefixed with
	// `keyring:`, comma-separated (`v2=...,v1=...`), or a single entry whose
	// version prefix is a clean 1..32 char ASCII [A-Za-z0-9._-] token and
	// whose '=' is not trailing base64 padding.
	if strings.Contains(raw, "=") && (explicitKeyring || strings.Contains(raw, ",") || !isBase64PaddingOnly(raw)) {
		parts := strings.Split(raw, ",")
		out := make([][]byte, 0, len(parts))
		for _, part := range parts {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			ver, mat, ok := strings.Cut(part, "=")
			ver = strings.TrimSpace(ver)
			mat = strings.TrimSpace(mat)
			if !ok || !isValidKeyVersionToken(ver) || mat == "" || isOnlyPaddingEquals(mat) {
				return [][]byte{[]byte(trimmed)}
			}
			out = append(out, []byte(mat))
		}
		if len(out) > 0 {
			return out
		}
	}
	return [][]byte{[]byte(trimmed)}
}

func isValidKeyVersionToken(ver string) bool {
	if len(ver) == 0 || len(ver) > 32 {
		return false
	}
	for i := 0; i < len(ver); i++ {
		c := ver[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '.' && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func isOnlyPaddingEquals(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] != '=' {
			return false
		}
	}
	return true
}

func isBase64PaddingOnly(s string) bool {
	idx := strings.IndexByte(s, '=')
	if idx < 0 {
		return false
	}
	for i := idx; i < len(s); i++ {
		if s[i] != '=' {
			return false
		}
	}
	return true
}

func deriveSealerAEAD(masterKey []byte, purpose string) (cipher.AEAD, error) {
	var rawKey []byte
	if len(masterKey) == 0 {
		rawKey = make([]byte, 32)
		if _, err := rand.Read(rawKey); err != nil {
			return nil, fmt.Errorf("routines/ingress: generate sealing key: %w", err)
		}
	} else {
		if purpose == "" {
			purpose = sealerPurposeDirect
		}
		derived, err := hkdf.Key(sha256.New, masterKey, []byte(sealerHKDFSalt), purpose, 32)
		if err != nil {
			return nil, fmt.Errorf("routines/ingress: derive sealing key: %w", err)
		}
		rawKey = derived
	}
	block, err := aes.NewCipher(rawKey)
	if err != nil {
		return nil, fmt.Errorf("routines/ingress: init aes cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("routines/ingress: init gcm: %w", err)
	}
	return aead, nil
}

func secretAAD(accountID, endpointID, routineID string) []byte {
	return []byte("hugo:webhook_endpoint:v1|" + accountID + "|" + endpointID + "|" + routineID)
}

// Seal encrypts secret with AAD bound to (accountID, endpointID, routineID) and
// returns the formatted `secret_hash` column value.
func (s *SecretSealer) Seal(accountID, endpointID, routineID, secret string) (string, error) {
	if s == nil || s.aead == nil {
		return "", fmt.Errorf("%w: nil secret sealer", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(accountID) == "" || strings.TrimSpace(endpointID) == "" || strings.TrimSpace(routineID) == "" || secret == "" {
		return "", fmt.Errorf("%w: account_id, endpoint_id, routine_id, and secret are required", ports.ErrInvalidInput)
	}
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("routines/ingress: nonce: %w", err)
	}
	ct := s.aead.Seal(nonce, nonce, []byte(secret), secretAAD(accountID, endpointID, routineID))
	digest := sha256.Sum256([]byte(secret))
	return sealedSecretVersionPrefix + hex.EncodeToString(digest[:]) + ":" + base64.RawURLEncoding.EncodeToString(ct), nil
}

// Unseal decrypts a `v1:<sha256>:<b64>` secret_hash value and validates both
// GCM authentication (with tenant/endpoint/routine AAD) and the SHA-256 digest.
func (s *SecretSealer) Unseal(accountID, endpointID, routineID, stored string) (string, error) {
	if !strings.HasPrefix(stored, sealedSecretVersionPrefix) {
		return "", ErrNotSealed
	}
	if s == nil || s.aead == nil {
		return "", ErrSecretCorrupt
	}
	rest := strings.TrimPrefix(stored, sealedSecretVersionPrefix)
	digestHex, b64, ok := strings.Cut(rest, ":")
	if !ok || len(digestHex) != 64 || b64 == "" {
		return "", ErrSecretCorrupt
	}
	expectedDigest, err := hex.DecodeString(digestHex)
	if err != nil || len(expectedDigest) != sha256.Size {
		return "", ErrSecretCorrupt
	}
	raw, err := base64.RawURLEncoding.DecodeString(b64)
	if err != nil || len(raw) <= s.aead.NonceSize() {
		return "", ErrSecretCorrupt
	}
	aad := secretAAD(accountID, endpointID, routineID)
	nonce := raw[:s.aead.NonceSize()]
	ct := raw[s.aead.NonceSize():]
	pt, err := s.aead.Open(nil, nonce, ct, aad)
	if err != nil {
		for _, fb := range s.fallbackAEADs {
			if len(raw) <= fb.NonceSize() {
				continue
			}
			if cand, fbErr := fb.Open(nil, raw[:fb.NonceSize()], raw[fb.NonceSize():], aad); fbErr == nil {
				pt = cand
				err = nil
				break
			}
		}
		if err != nil {
			return "", ErrSecretCorrupt
		}
	}
	actualDigest := sha256.Sum256(pt)
	if !hmac.Equal(actualDigest[:], expectedDigest) {
		return "", ErrSecretCorrupt
	}
	return string(pt), nil
}

// --- HMAC Signing & Constant-Time Verification ---

// SignPayload computes the canonical `X-Hugo-Signature` header value
// (`sha256=<lowercase hex hmac-sha256>`) for body using secret.
func SignPayload(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	return SignaturePrefix + hex.EncodeToString(mac.Sum(nil))
}

// VerifySignature performs strict constant-time HMAC-SHA256 verification of
// header (`sha256=<64-hex>`) over body using secret.
func VerifySignature(secret, header string, body []byte) bool {
	if secret == "" {
		return false
	}
	raw := strings.TrimSpace(header)
	if len(raw) != len(SignaturePrefix)+64 {
		return false
	}
	if !strings.EqualFold(raw[:len(SignaturePrefix)], SignaturePrefix) {
		return false
	}
	presented, err := hex.DecodeString(raw[len(SignaturePrefix):])
	if err != nil || len(presented) != sha256.Size {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	expected := mac.Sum(nil)
	return hmac.Equal(presented, expected)
}

func generateWebhookSecret() (string, error) {
	buf := make([]byte, webhookSecretByteLen)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("routines/ingress: generate webhook secret: %w", err)
	}
	return webhookSecretPrefix + hex.EncodeToString(buf), nil
}

// --- Untrusted Input Delimiter Wrapping (DOMAIN-FLOWS.md F2) ---

// WrapUntrustedContent wraps untrusted webhook or inbound email content inside
// escaped `<untrusted_content source="..." trust="untrusted">` delimiters so
// prompt-injection payloads cannot break out of the boundary.
func WrapUntrustedContent(source taint.Source, raw []byte, maxBytes int) (wrapped string, truncated bool) {
	if source == "" || !source.IsUntrusted() {
		source = taint.SourceExternal
	}
	if maxBytes <= 0 {
		maxBytes = defaultMaxInlineBodyBytes
	}
	snippet := raw
	if len(snippet) > maxBytes {
		snippet = snippet[:maxBytes]
		truncated = true
	}
	escaped := escapeUntrustedTags(string(snippet))
	var sb strings.Builder
	sb.WriteString(`<untrusted_content source="`)
	sb.WriteString(string(source))
	sb.WriteString(`" trust="untrusted">`)
	sb.WriteByte('\n')
	sb.WriteString(escaped)
	if !strings.HasSuffix(escaped, "\n") {
		sb.WriteByte('\n')
	}
	sb.WriteString(`</untrusted_content>`)
	return sb.String(), truncated
}

func escapeUntrustedTags(s string) string {
	const (
		openTag  = "<untrusted_content"
		closeTag = "</untrusted_content"
	)
	out := replaceCaseInsensitive(s, closeTag, "&lt;/untrusted_content")
	out = replaceCaseInsensitive(out, openTag, "&lt;untrusted_content")
	return out
}

func replaceCaseInsensitive(s, target, replacement string) string {
	lower := strings.ToLower(s)
	lowerTarget := strings.ToLower(target)
	if !strings.Contains(lower, lowerTarget) {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s) + 16)
	pos := 0
	for {
		idx := strings.Index(lower[pos:], lowerTarget)
		if idx < 0 {
			sb.WriteString(s[pos:])
			break
		}
		sb.WriteString(s[pos : pos+idx])
		sb.WriteString(replacement)
		pos += idx + len(target)
	}
	return sb.String()
}

// --- Per-Endpoint Unverified Rate Limiter ---

type tokenBucket struct {
	tokens   float64
	lastTime time.Time
}

type endpointRateLimiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	clock   ports.Clock
	buckets map[string]*tokenBucket
}

func newEndpointRateLimiter(limit int, window time.Duration, clk ports.Clock) *endpointRateLimiter {
	if limit <= 0 {
		limit = DefaultUnverifiedRateLimit
	}
	if window <= 0 {
		window = DefaultUnverifiedRateWindow
	}
	if clk == nil {
		clk = ports.RealClock{}
	}
	return &endpointRateLimiter{
		limit:   limit,
		window:  window,
		clock:   clk,
		buckets: make(map[string]*tokenBucket),
	}
}

func (l *endpointRateLimiter) Allow(key string) (allowed bool, retryAfter time.Duration) {
	if l == nil {
		return true, 0
	}
	now := l.clock.Now().UTC()
	ratePerSec := float64(l.limit) / l.window.Seconds()

	l.mu.Lock()
	defer l.mu.Unlock()

	if len(l.buckets) > defaultMaxDedupeEntries {
		cutoff := now.Add(-2 * l.window)
		for k, b := range l.buckets {
			if b.lastTime.Before(cutoff) {
				delete(l.buckets, k)
			}
		}
	}

	b, ok := l.buckets[key]
	if !ok {
		b = &tokenBucket{
			tokens:   float64(l.limit),
			lastTime: now,
		}
		l.buckets[key] = b
	}

	elapsed := now.Sub(b.lastTime).Seconds()
	if elapsed > 0 {
		b.tokens = math.Min(float64(l.limit), b.tokens+elapsed*ratePerSec)
		b.lastTime = now
	}

	if b.tokens >= 1.0 {
		b.tokens -= 1.0
		return true, 0
	}

	needed := 1.0 - b.tokens
	secs := math.Ceil(needed / ratePerSec)
	if secs < 1 {
		secs = 1
	}
	return false, time.Duration(secs) * time.Second
}

// --- Handler Configuration & Construction ---

// Config configures the routine webhook and inbound email ingress Handler.
type Config struct {
	// Routines loads tenant-scoped routines (required).
	Routines RoutineStore

	// Triggers lists routine triggers for webhook/email matching (required).
	Triggers TriggerStore

	// Webhooks persists tenant-scoped webhook_endpoints rows (required).
	Webhooks WebhookEndpointStore

	// EndpointLookup resolves public endpointId -> tenant WebhookEndpoint
	// (required for receiveWebhook).
	EndpointLookup EndpointLookup

	// InboundEmails persists tenant-scoped inbound_emails rows (required for
	// receiveInboundEmail).
	InboundEmails InboundEmailStore

	// MailVerifier verifies signed inbound email webhooks (required for
	// receiveInboundEmail).
	MailVerifier ports.InboundMailVerifier

	// BotAddresses maps inbound recipient addresses to (account_id, bot_id)
	// (required for receiveInboundEmail).
	BotAddresses BotAddressResolver

	// Blobs stores raw webhook payloads, email payloads, and email attachments
	// (required).
	Blobs ports.Blobs

	// BlobMeta optionally records relational blob metadata rows alongside
	// Blobs.Put writes.
	BlobMeta BlobMetaStore

	// Dispatcher claims and dispatches routine fires (required).
	Dispatcher FireDispatcher

	// Sealer seals and unseals webhook signing secrets into secret_hash.
	// When nil, a new SecretSealer is created with an ephemeral random key.
	Sealer *SecretSealer

	// SecretResolver optionally resolves secrets for externally seeded
	// webhook_endpoints whose secret_hash was not sealed by Sealer.
	SecretResolver SecretResolver

	// DeliveryDedupeRepo optionally persists cross-minute delivery receipts.
	// Defaults to a bounded in-memory TTL store.
	DeliveryDedupeRepo ports.Repo[httpx.IdempotencyRecord]

	// RotateIdempotencyRepo optionally persists Idempotency-Key responses for
	// rotateRoutineWebhook. Defaults to a bounded in-memory TTL store.
	RotateIdempotencyRepo ports.Repo[httpx.IdempotencyRecord]

	// BaseURL optionally configures the public URL prefix returned by
	// getRoutineWebhook and rotateRoutineWebhook (e.g. "https://hugo.localtest.me").
	BaseURL string

	// MaxBodyBytes optionally overrides the 1 MiB body limit (capped at 1 MiB).
	MaxBodyBytes int64

	// UnverifiedRateLimit sets per-endpoint unverified request allowance per
	// UnverifiedRateWindow (defaults to DefaultUnverifiedRateLimit).
	UnverifiedRateLimit int

	// UnverifiedRateWindow sets the refill window for unverified rate limiting
	// (defaults to DefaultUnverifiedRateWindow).
	UnverifiedRateWindow time.Duration

	// DedupeTTL sets how long cross-minute delivery receipts are retained
	// (defaults to DefaultDedupeTTL).
	DedupeTTL time.Duration

	// Clock controls timestamps and rate-limiter time (defaults to RealClock).
	Clock ports.Clock

	// Logger emits secret-safe `rtn.rtn_webhook` structured logs.
	Logger *slog.Logger
}

// Handler serves the four RTN-WEBHOOK OpenAPI endpoints.
type Handler struct {
	routines       RoutineStore
	triggers       TriggerStore
	webhooks       WebhookEndpointStore
	endpointLookup EndpointLookup
	inboundEmails  InboundEmailStore
	mailVerifier   ports.InboundMailVerifier
	botAddresses   BotAddressResolver
	blobs          ports.Blobs
	blobMeta       BlobMetaStore
	dispatcher     FireDispatcher
	sealer         *SecretSealer
	secretResolver SecretResolver
	dedupeRepo     ports.Repo[httpx.IdempotencyRecord]
	rotateIdem     *httpx.IdempotencyMiddleware
	baseURL        string
	maxBodyBytes   int64
	dedupeTTL      time.Duration
	rateLimiter    *endpointRateLimiter
	clock          ports.Clock
	logger         *slog.Logger

	deliveryMu    sync.Mutex
	deliveryLocks map[string]*deliveryLockEntry
}

type deliveryLockEntry struct {
	mu   sync.Mutex
	refs int
}

// NewHandler validates cfg and returns an initialized ingress Handler.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.Routines == nil {
		return nil, fmt.Errorf("%w: ingress handler requires Routines store", ports.ErrInvalidInput)
	}
	if cfg.Triggers == nil {
		return nil, fmt.Errorf("%w: ingress handler requires Triggers store", ports.ErrInvalidInput)
	}
	if cfg.Webhooks == nil {
		return nil, fmt.Errorf("%w: ingress handler requires Webhooks store", ports.ErrInvalidInput)
	}
	if cfg.Blobs == nil {
		return nil, fmt.Errorf("%w: ingress handler requires ports.Blobs", ports.ErrInvalidInput)
	}
	if cfg.Dispatcher == nil {
		return nil, fmt.Errorf("%w: ingress handler requires FireDispatcher", ports.ErrInvalidInput)
	}

	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	sealer := cfg.Sealer
	if sealer == nil {
		var err error
		sealer, err = NewSecretSealer(nil)
		if err != nil {
			return nil, err
		}
	}

	maxBody := cfg.MaxBodyBytes
	if maxBody <= 0 || maxBody > MaxBodyBytes {
		maxBody = MaxBodyBytes
	}

	dedupeTTL := cfg.DedupeTTL
	if dedupeTTL <= 0 {
		dedupeTTL = DefaultDedupeTTL
	}

	dedupeRepo := cfg.DeliveryDedupeRepo
	if dedupeRepo == nil {
		dedupeRepo = newMemoryRecordRepo(clk, defaultMaxDedupeEntries)
	}

	rotateRepo := cfg.RotateIdempotencyRepo
	if rotateRepo == nil {
		rotateRepo = newMemoryRecordRepo(clk, defaultMaxRotateEntries)
	}
	rotateMW := httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
		Repo:  &nonTransientRecordRepo{inner: rotateRepo},
		Clock: clk,
		TTL:   DefaultRotateIdempotencyTTL,
	})

	return &Handler{
		routines:       cfg.Routines,
		triggers:       cfg.Triggers,
		webhooks:       cfg.Webhooks,
		endpointLookup: cfg.EndpointLookup,
		inboundEmails:  cfg.InboundEmails,
		mailVerifier:   cfg.MailVerifier,
		botAddresses:   cfg.BotAddresses,
		blobs:          cfg.Blobs,
		blobMeta:       cfg.BlobMeta,
		dispatcher:     cfg.Dispatcher,
		sealer:         sealer,
		secretResolver: cfg.SecretResolver,
		dedupeRepo:     dedupeRepo,
		rotateIdem:     rotateMW,
		baseURL:        sanitizeBaseURL(cfg.BaseURL),
		maxBodyBytes:   maxBody,
		dedupeTTL:      dedupeTTL,
		rateLimiter:    newEndpointRateLimiter(cfg.UnverifiedRateLimit, cfg.UnverifiedRateWindow, clk),
		clock:          clk,
		logger:         logger,
		deliveryLocks:  make(map[string]*deliveryLockEntry),
	}, nil
}

// --- Authenticated Management Handlers ---

// GetRoutineWebhook serves `GET /api/v1/routines/{routineId}/webhook`.
func (h *Handler) GetRoutineWebhook(w http.ResponseWriter, r *http.Request, routineId string) {
	ctx, acct, ok := resolveTenantContext(r.Context())
	if !ok {
		httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, authzenforcer.ErrUnauthenticated)
		return
	}

	routineID := strings.TrimSpace(routineId)
	if routineID == "" {
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusBadRequest),
			Status:  http.StatusBadRequest,
			Code:    httpx.CodeInvalidRequest,
			Detail:  "routineId path parameter is required",
			Pointer: "/path/routineId",
			TraceID: httpx.TraceIDFromContext(ctx),
		})
		return
	}

	routine, err := h.routines.Get(ctx, routineID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.logOutcome(ctx, acct, "", "", "get_not_found")
			httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, err)
			return
		}
		h.logOutcome(ctx, acct, "", "", "get_error")
		httpx.FromError(w, r.WithContext(ctx), err)
		return
	}

	ep, err := h.getWebhookByRoutine(ctx, routine.ID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.logOutcome(ctx, acct, routine.BotID, "", "get_endpoint_not_found")
			httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, err)
			return
		}
		h.logOutcome(ctx, acct, routine.BotID, "", "get_error")
		httpx.FromError(w, r.WithContext(ctx), err)
		return
	}

	endpointURL := h.endpointURL(r, ep.ID)
	sigHeader := HeaderSignature
	createdAt := ep.CreatedAt.UTC()
	resp := gen.WebhookEndpoint{
		Id:              strPtr(ep.ID),
		RoutineId:       strPtr(ep.RoutineID),
		BotId:           strPtr(routine.BotID),
		Url:             strPtr(endpointURL),
		SignatureHeader: strPtr(sigHeader),
		CreatedAt:       &createdAt,
	}

	stampResponseHeaders(w)
	h.logOutcome(ctx, acct, routine.BotID, "", "get_ok")
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

// RotateRoutineWebhook serves `POST /api/v1/routines/{routineId}/webhook:rotate`.
func (h *Handler) RotateRoutineWebhook(w http.ResponseWriter, r *http.Request, routineId string, params gen.RotateRoutineWebhookParams) {
	ctx, acct, ok := resolveTenantContext(r.Context())
	if !ok {
		httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, authzenforcer.ErrUnauthenticated)
		return
	}

	rWithTenant := r.WithContext(ctx)
	rawKey := rWithTenant.Header.Get(httpx.HeaderIdempotencyKey)
	if rawKey == "" && params.IdempotencyKey != nil {
		rawKey = *params.IdempotencyKey
	}
	if rawKey != "" {
		if !isValidIdempotencyKey(rawKey) {
			httpx.WriteProblem(w, httpx.Problem{
				Type:    httpx.DefaultProblemType,
				Title:   http.StatusText(http.StatusBadRequest),
				Status:  http.StatusBadRequest,
				Code:    httpx.CodeInvalidRequest,
				Detail:  "Idempotency-Key must be 1 to 128 printable ASCII characters",
				Pointer: "/header/Idempotency-Key",
				TraceID: httpx.TraceIDFromContext(ctx),
			})
			return
		}
		if h.rotateIdem != nil {
			reqForIdem := rWithTenant
			if reqForIdem.Header.Get(httpx.HeaderIdempotencyKey) == "" {
				reqForIdem = rWithTenant.Clone(ctx)
				reqForIdem.Header.Set(httpx.HeaderIdempotencyKey, strings.TrimSpace(rawKey))
			}
			h.rotateIdem.Middleware(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
				h.handleRotateRoutineWebhook(rw, req, acct, routineId)
			})).ServeHTTP(w, reqForIdem)
			return
		}
	}

	h.handleRotateRoutineWebhook(w, rWithTenant, acct, routineId)
}

func (h *Handler) handleRotateRoutineWebhook(w http.ResponseWriter, r *http.Request, acct, routineId string) {
	ctx := r.Context()
	routineID := strings.TrimSpace(routineId)
	if routineID == "" {
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusBadRequest),
			Status:  http.StatusBadRequest,
			Code:    httpx.CodeInvalidRequest,
			Detail:  "routineId path parameter is required",
			Pointer: "/path/routineId",
			TraceID: httpx.TraceIDFromContext(ctx),
		})
		return
	}

	routine, err := h.routines.Get(ctx, routineID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.logOutcome(ctx, acct, "", "", "rotate_not_found")
			httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, err)
			return
		}
		h.logOutcome(ctx, acct, "", "", "rotate_error")
		httpx.FromError(w, r, err)
		return
	}

	now := h.clock.Now().UTC()
	var ep storeroutines.WebhookEndpoint
	existing, err := h.getWebhookByRoutine(ctx, routine.ID)
	switch {
	case err == nil:
		ep = existing
	case errors.Is(err, ports.ErrNotFound):
		ep = storeroutines.WebhookEndpoint{
			ID:        storeroutines.NewULID(),
			AccountID: acct,
			RoutineID: routine.ID,
			CreatedAt: now,
		}
	default:
		h.logOutcome(ctx, acct, routine.BotID, "", "rotate_error")
		httpx.FromError(w, r, err)
		return
	}

	plaintextSecret, err := generateWebhookSecret()
	if err != nil {
		h.logOutcome(ctx, acct, routine.BotID, "", "rotate_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, err)
		return
	}

	sealed, err := h.sealer.Seal(acct, ep.ID, routine.ID, plaintextSecret)
	if err != nil {
		h.logOutcome(ctx, acct, routine.BotID, "", "rotate_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, err)
		return
	}
	ep.AccountID = acct
	ep.RoutineID = routine.ID
	ep.SecretHash = sealed

	if err := h.webhooks.Put(ctx, ep); err != nil {
		h.logOutcome(ctx, acct, routine.BotID, "", "rotate_error")
		httpx.FromError(w, r, err)
		return
	}

	endpointURL := h.endpointURL(r, ep.ID)
	sigHeader := HeaderSignature
	createdAt := ep.CreatedAt.UTC()
	resp := gen.WebhookEndpoint{
		Id:              strPtr(ep.ID),
		RoutineId:       strPtr(ep.RoutineID),
		BotId:           strPtr(routine.BotID),
		Url:             strPtr(endpointURL),
		SignatureHeader: strPtr(sigHeader),
		Secret:          strPtr(plaintextSecret),
		CreatedAt:       &createdAt,
	}

	stampResponseHeaders(w)
	h.logOutcome(ctx, acct, routine.BotID, "", "rotate_ok")
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

// --- Public Webhook Ingress Handler ---

// ReceiveWebhook serves `POST /api/v1/hooks/{endpointId}`.
func (h *Handler) ReceiveWebhook(w http.ResponseWriter, r *http.Request, endpointId string, params gen.ReceiveWebhookParams) {
	ctx := r.Context()
	epID := strings.TrimSpace(endpointId)
	if epID == "" {
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusBadRequest),
			Status:  http.StatusBadRequest,
			Code:    httpx.CodeInvalidRequest,
			Detail:  "endpointId path parameter is required",
			Pointer: "/path/endpointId",
			TraceID: httpx.TraceIDFromContext(ctx),
		})
		return
	}

	// Enforce 1 MiB body limit before reading or storing anything.
	body, tooLarge, err := h.readBoundedBody(r)
	if tooLarge {
		h.logOutcome(ctx, "", "", "", "webhook_payload_too_large")
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusRequestEntityTooLarge),
			Status:  http.StatusRequestEntityTooLarge,
			Code:    httpx.CodePayloadTooLarge,
			Detail:  fmt.Sprintf("webhook payload exceeds maximum allowed size of %d bytes", h.maxBodyBytes),
			TraceID: httpx.TraceIDFromContext(ctx),
		})
		return
	}
	if err != nil {
		h.logOutcome(ctx, "", "", "", "webhook_read_error")
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		return
	}

	// Extract signature header.
	sigHeader := r.Header.Get(HeaderSignature)
	if sigHeader == "" && params.XHugoSignature != nil {
		sigHeader = *params.XHugoSignature
	}
	if strings.TrimSpace(sigHeader) == "" {
		h.rejectUnverified(w, ctx, "webhook:"+epID, "", "", "webhook_missing_signature", "missing or invalid X-Hugo-Signature header")
		return
	}

	if h.endpointLookup == nil {
		h.logOutcome(ctx, "", "", "", "webhook_lookup_unavailable")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, ports.ErrProviderUnavailable)
		return
	}

	ep, err := h.endpointLookup.LookupEndpoint(ctx, epID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			// Rate-limit unverified probes against unknown endpoint IDs too.
			h.rejectUnverified(w, ctx, "webhook:"+epID, "", "", "webhook_bad_signature", "missing or invalid X-Hugo-Signature header")
			return
		}
		h.logOutcome(ctx, "", "", "", "webhook_lookup_error")
		httpx.FromError(w, r, err)
		return
	}

	secret, err := h.resolveEndpointSecret(ctx, ep)
	if err != nil || !VerifySignature(secret, sigHeader, body) {
		h.rejectUnverified(w, ctx, "webhook:"+ep.ID, ep.AccountID, "", "webhook_bad_signature", "invalid X-Hugo-Signature header")
		return
	}

	tenantCtx := ports.WithAccount(ctx, ep.AccountID)

	// Extract optional provider timestamp for payload metadata and minute-bucketed
	// fallback deduplication when no Idempotency-Key / X-Hugo-Delivery header exists.
	providerTS := extractProviderTimestamp(r, time.Time{})

	// Derive event_id from Idempotency-Key, X-Hugo-Delivery, or body SHA-256 hash.
	eventID, problem := deriveWebhookEventID(r, params.IdempotencyKey, body, providerTS)
	if problem != nil {
		problem.TraceID = httpx.TraceIDFromContext(ctx)
		httpx.WriteProblem(w, *problem)
		return
	}

	routine, err := h.routines.Get(tenantCtx, ep.RoutineID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.logOutcome(tenantCtx, ep.AccountID, "", "", "webhook_routine_not_found")
			httpx.ErrorContext(w, tenantCtx, http.StatusNotFound, httpx.CodeNotFound, err)
			return
		}
		h.logOutcome(tenantCtx, ep.AccountID, "", "", "webhook_routine_error")
		httpx.FromError(w, r.WithContext(tenantCtx), err)
		return
	}

	if !routine.Enabled {
		now := h.clock.Now().UTC()
		dispatched := false
		duplicate := false
		status := string(fire.StatusSkipped)
		resp := gen.WebhookEndpoint{
			Id:         strPtr(ep.ID),
			RoutineId:  strPtr(routine.ID),
			BotId:      strPtr(routine.BotID),
			EventId:    strPtr(eventID),
			Dispatched: &dispatched,
			Duplicate:  &duplicate,
			Status:     strPtr(status),
			CreatedAt:  &now,
		}
		stampResponseHeaders(w)
		h.logOutcome(tenantCtx, ep.AccountID, routine.BotID, "", "webhook_routine_disabled")
		_ = httpx.WriteJSON(w, http.StatusOK, resp)
		return
	}

	// Serialize concurrent duplicate deliveries for the same (account, endpoint, event_id).
	dedupeKey := "webhook:" + ep.ID + ":" + eventID
	unlock := h.lockDelivery(ep.AccountID + "|" + dedupeKey)
	defer unlock()

	// Always pass actual ingestion time as ScheduledAt so event-driven webhooks
	// carrying older provider timestamps are never dropped as skipped_late.
	now := h.clock.Now().UTC()

	claimStatus, existingReceipt, claimErr := h.claimDelivery(tenantCtx, ep.ID, dedupeKey, now)
	if claimErr != nil {
		h.logOutcome(tenantCtx, ep.AccountID, routine.BotID, "", "webhook_dedupe_error")
		httpx.FromError(w, r.WithContext(tenantCtx), claimErr)
		return
	}
	if claimStatus == deliveryClaimDuplicate {
		if existingReceipt.EventID == "" {
			existingReceipt.EventID = eventID
		}
		if existingReceipt.CreatedAt.IsZero() {
			existingReceipt.CreatedAt = now
		}
		if existingReceipt.FireID == "" {
			if trig, tErr := h.resolveWebhookTrigger(tenantCtx, ep, routine); tErr == nil {
				existingReceipt.FireID = fire.FireID(routine.ID, trig.ID, existingReceipt.CreatedAt, eventID)
			}
		}
		if existingReceipt.BlobSHA == "" {
			sum := sha256.Sum256(body)
			existingReceipt.BlobSHA = hex.EncodeToString(sum[:])
		}
		dispatched := false
		duplicate := true
		status := "duplicate"
		createdAt := existingReceipt.CreatedAt.UTC()
		resp := gen.WebhookEndpoint{
			Id:         strPtr(ep.ID),
			RoutineId:  strPtr(routine.ID),
			BotId:      strPtr(routine.BotID),
			EventId:    strPtr(existingReceipt.EventID),
			FireId:     strPtrNonEmpty(existingReceipt.FireID),
			BlobSha:    strPtrNonEmpty(existingReceipt.BlobSHA),
			Dispatched: &dispatched,
			Duplicate:  &duplicate,
			Status:     strPtr(status),
			CreatedAt:  &createdAt,
		}
		stampResponseHeaders(w)
		h.logOutcome(tenantCtx, ep.AccountID, routine.BotID, existingReceipt.FireID, "webhook_duplicate")
		_ = httpx.WriteJSON(w, http.StatusOK, resp)
		return
	}

	completed := false
	defer func() {
		if !completed {
			h.releaseDelivery(tenantCtx, ep.ID, dedupeKey)
		}
	}()

	contentType := normalizeMediaType(r.Header.Get("Content-Type"), "application/octet-stream")
	blobInfo, err := h.storeBlob(tenantCtx, ep.AccountID, body, contentType)
	if err != nil {
		h.logOutcome(tenantCtx, ep.AccountID, routine.BotID, "", "webhook_blob_error")
		httpx.FromError(w, r.WithContext(tenantCtx), err)
		return
	}

	trigger, err := h.resolveWebhookTrigger(tenantCtx, ep, routine)
	if err != nil {
		h.logOutcome(tenantCtx, ep.AccountID, routine.BotID, "", "webhook_trigger_error")
		httpx.FromError(w, r.WithContext(tenantCtx), err)
		return
	}

	wrapped, truncated := WrapUntrustedContent(taint.SourceWebhook, body, defaultMaxInlineBodyBytes)
	payloadDoc := UntrustedIngressPayload{
		Kind:              "webhook",
		Source:            taint.SourceWebhook,
		Untrusted:         true,
		TaintRequired:     true,
		EventID:           eventID,
		BlobSHA:           blobInfo.SHA256,
		ContentType:       contentType,
		EndpointID:        ep.ID,
		ProviderTimestamp: providerTS,
		WrappedContent:    wrapped,
		Truncated:         truncated,
	}
	payloadBytes, err := json.Marshal(payloadDoc)
	if err != nil {
		h.logOutcome(tenantCtx, ep.AccountID, routine.BotID, "", "webhook_marshal_error")
		httpx.ErrorContext(w, tenantCtx, http.StatusInternalServerError, httpx.CodeInternal, err)
		return
	}

	res, err := h.dispatcher.Fire(tenantCtx, cloud.DispatchRequest{
		Routine:     toFireRoutine(routine),
		Trigger:     trigger,
		ScheduledAt: now,
		EventID:     eventID,
		Payload:     payloadBytes,
	})
	if err != nil {
		if !res.Dispatched {
			h.logOutcome(tenantCtx, ep.AccountID, routine.BotID, "", "webhook_dispatch_error")
			httpx.FromError(w, r.WithContext(tenantCtx), err)
			return
		}
		// commands.Enqueue already durably committed the routine.fire command
		// before a post-enqueue failure (e.g. runs.Put or publishFiredEvent).
		// Keep the dedupe claim sealed so retries across UTC minute boundaries
		// cannot double-dispatch.
		fireID := res.FireID
		if fireID == "" {
			fireID = fire.FireID(routine.ID, trigger.ID, now, eventID)
		}
		completed = true
		receipt := deliveryReceipt{
			ID:        ep.ID,
			RoutineID: routine.ID,
			BotID:     routine.BotID,
			EventID:   eventID,
			FireID:    fireID,
			BlobSHA:   blobInfo.SHA256,
			CreatedAt: now,
		}
		h.completeDelivery(tenantCtx, ep.ID, dedupeKey, receipt)
		h.logOutcome(tenantCtx, ep.AccountID, routine.BotID, fireID, "webhook_post_dispatch_error")
		httpx.FromError(w, r.WithContext(tenantCtx), err)
		return
	}

	completed = true
	receipt := deliveryReceipt{
		ID:        ep.ID,
		RoutineID: routine.ID,
		BotID:     routine.BotID,
		EventID:   eventID,
		FireID:    res.FireID,
		BlobSHA:   blobInfo.SHA256,
		CreatedAt: now,
	}
	h.completeDelivery(tenantCtx, ep.ID, dedupeKey, receipt)

	duplicate := !res.Claimed
	dispatched := res.Claimed
	status := string(res.Status)
	outcome := "webhook_dispatched"
	if duplicate {
		status = "duplicate"
		outcome = "webhook_duplicate"
	} else if status == "" {
		if res.Dispatched {
			status = string(fire.StatusDispatched)
		} else {
			status = string(fire.StatusPending)
		}
	}

	resp := gen.WebhookEndpoint{
		Id:         strPtr(ep.ID),
		RoutineId:  strPtr(routine.ID),
		BotId:      strPtr(routine.BotID),
		EventId:    strPtr(eventID),
		FireId:     strPtrNonEmpty(res.FireID),
		BlobSha:    strPtr(blobInfo.SHA256),
		Dispatched: &dispatched,
		Duplicate:  &duplicate,
		Status:     strPtr(status),
		CreatedAt:  &now,
	}

	stampResponseHeaders(w)
	h.logOutcome(tenantCtx, ep.AccountID, routine.BotID, res.FireID, outcome)
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

// --- Shared Helpers ---

func (h *Handler) readBoundedBody(r *http.Request) ([]byte, bool, error) {
	if r == nil || r.Body == nil {
		return nil, false, nil
	}
	if r.ContentLength > h.maxBodyBytes {
		return nil, true, nil
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, h.maxBodyBytes+1))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return nil, true, nil
		}
		return nil, false, err
	}
	if int64(len(data)) > h.maxBodyBytes {
		return nil, true, nil
	}
	return data, false, nil
}

func (h *Handler) rejectUnverified(w http.ResponseWriter, ctx context.Context, limitKey, accountID, botID, outcome, detail string) {
	allowed, retryAfter := h.rateLimiter.Allow(limitKey)
	if !allowed {
		secs := int(math.Ceil(retryAfter.Seconds()))
		if secs < 1 {
			secs = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		h.logOutcome(ctx, accountID, botID, "", "rate_limited")
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusTooManyRequests),
			Status:  http.StatusTooManyRequests,
			Code:    httpx.CodeRateLimited,
			Detail:  "too many unverified ingress requests",
			TraceID: httpx.TraceIDFromContext(ctx),
		})
		return
	}
	h.logOutcome(ctx, accountID, botID, "", outcome)
	httpx.WriteProblem(w, httpx.Problem{
		Type:    httpx.DefaultProblemType,
		Title:   http.StatusText(http.StatusUnauthorized),
		Status:  http.StatusUnauthorized,
		Code:    httpx.CodeBadSignature,
		Detail:  detail,
		TraceID: httpx.TraceIDFromContext(ctx),
	})
}

func (h *Handler) resolveEndpointSecret(ctx context.Context, ep storeroutines.WebhookEndpoint) (string, error) {
	if h.sealer != nil {
		secret, err := h.sealer.Unseal(ep.AccountID, ep.ID, ep.RoutineID, ep.SecretHash)
		if err == nil {
			return secret, nil
		}
		if !errors.Is(err, ErrNotSealed) {
			return "", err
		}
	}
	if h.secretResolver != nil {
		return h.secretResolver.ResolveSecret(ctx, ep)
	}
	return "", ports.ErrNotFound
}

func (h *Handler) storeBlob(ctx context.Context, accountID string, body []byte, contentType string) (ports.BlobInfo, error) {
	info, err := h.blobs.Put(ctx, bytes.NewReader(body), contentType)
	if err != nil {
		return ports.BlobInfo{}, err
	}
	if h.blobMeta != nil {
		ct := contentType
		meta := devices.Blob{
			SHA256:      info.SHA256,
			AccountID:   accountID,
			Size:        info.Size,
			ContentType: &ct,
			CreatedAt:   h.clock.Now().UTC(),
		}
		if pia, ok := h.blobMeta.(blobMetaPutIfAbsent); ok {
			_, _ = pia.PutIfAbsent(ctx, meta)
		} else {
			if err := h.blobMeta.Put(ctx, meta); err != nil && !errors.Is(err, ports.ErrConflict) {
				// Best-effort relational index when object storage already persisted the blob.
				h.logOutcome(ctx, accountID, "", "", "blob_meta_warn")
			}
		}
	}
	return info, nil
}

func (h *Handler) resolveWebhookTrigger(ctx context.Context, ep storeroutines.WebhookEndpoint, routine storeroutines.Routine) (fire.Trigger, error) {
	var cursor string
	for {
		page, err := h.triggers.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  100,
			Filter: map[string]string{"routine_id": routine.ID},
		})
		if err != nil {
			return fire.Trigger{}, err
		}
		for _, t := range page.Items {
			if fire.TriggerKind(t.Kind) == fire.TriggerWebhook {
				return toFireTrigger(t), nil
			}
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	// Synthesize a deterministic webhook trigger bound to the endpoint when no
	// explicit routine_triggers row was provisioned yet.
	return fire.Trigger{
		ID:        ep.ID,
		AccountID: ep.AccountID,
		RoutineID: routine.ID,
		Kind:      fire.TriggerWebhook,
		Spec:      json.RawMessage(`{}`),
	}, nil
}

func (h *Handler) endpointURL(r *http.Request, endpointID string) string {
	base := h.baseURL
	if base == "" && r != nil {
		host := strings.TrimSpace(r.Host)
		if isValidRequestHost(host) {
			scheme := "https"
			if r.TLS == nil {
				if proto, ok := sanitizeForwardedProto(r.Header.Get("X-Forwarded-Proto")); ok {
					scheme = proto
				} else if isLoopbackHost(host) {
					scheme = "http"
				}
			}
			base = scheme + "://" + host
		}
	}
	if base == "" {
		base = DefaultBaseURL
	}
	return base + "/api/v1/hooks/" + url.PathEscape(endpointID)
}

func resolveBaseURL(a *app.App) string {
	if a != nil {
		if base := sanitizeBaseURL(a.Config.BaseURL); base != "" {
			if base == DefaultBaseURL && strings.TrimSpace(os.Getenv(envBaseURL)) == "" {
				if pub := sanitizeBaseURL(os.Getenv(envPublicBaseURL)); pub != "" {
					return pub
				}
			}
			return base
		}
	}
	if base := sanitizeBaseURL(os.Getenv(envBaseURL)); base != "" {
		return base
	}
	return sanitizeBaseURL(os.Getenv(envPublicBaseURL))
}

func isPublicKMSResourceName(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(strings.ToLower(trimmed), "gcpkms://") {
		return true
	}
	parts := strings.Split(trimmed, "/")
	if len(parts) != 8 && len(parts) != 10 {
		return false
	}
	return parts[0] == "projects" &&
		parts[2] == "locations" &&
		parts[4] == "keyRings" &&
		parts[6] == "cryptoKeys" &&
		(len(parts) == 8 || parts[8] == "cryptoKeyVersions")
}

func sanitizeBaseURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u == nil {
		return ""
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "http" && scheme != "https" {
		return ""
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return ""
	}
	host := strings.TrimSpace(u.Host)
	if !isValidRequestHost(host) {
		return ""
	}
	cleanPath := strings.TrimRight(u.EscapedPath(), "/")
	if strings.Contains(cleanPath, "..") {
		return ""
	}
	return scheme + "://" + host + cleanPath
}

func sanitizeForwardedProto(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	first, _, _ := strings.Cut(trimmed, ",")
	token := strings.ToLower(strings.TrimSpace(first))
	if token == "https" || token == "http" {
		return token, true
	}
	return "", false
}

func isValidRequestHost(rawHost string) bool {
	host := strings.TrimSpace(rawHost)
	if host == "" || len(host) > 255 {
		return false
	}
	for i := 0; i < len(host); i++ {
		c := host[i]
		if c <= 0x20 || c >= 0x7f {
			return false
		}
		switch c {
		case '/', '\\', '?', '#', '@', ',', ';', '"', '\'', '<', '>', '`':
			return false
		}
	}

	hostname := host
	if strings.HasPrefix(host, "[") {
		if strings.HasSuffix(host, "]") {
			ip := strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
			return net.ParseIP(ip) != nil
		}
		h, p, err := net.SplitHostPort(host)
		if err != nil || !isValidPort(p) {
			return false
		}
		return net.ParseIP(h) != nil
	}
	if strings.Contains(host, ":") {
		h, p, err := net.SplitHostPort(host)
		if err != nil || !isValidPort(p) {
			return false
		}
		hostname = h
	}
	if hostname == "" {
		return false
	}
	if ip := net.ParseIP(hostname); ip != nil {
		return true
	}
	if strings.HasPrefix(hostname, ".") || strings.HasSuffix(hostname, ".") {
		return false
	}
	for _, label := range strings.Split(hostname, ".") {
		if len(label) == 0 || len(label) > 63 {
			return false
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
			if !isAlphaNum && c != '-' {
				return false
			}
		}
	}
	return true
}

func isValidPort(raw string) bool {
	if raw == "" || len(raw) > 5 {
		return false
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return false
		}
	}
	n, err := strconv.Atoi(raw)
	return err == nil && n >= 1 && n <= 65535
}

func isLoopbackHost(host string) bool {
	hostname := host
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		hostname = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	} else if h, _, err := net.SplitHostPort(host); err == nil {
		hostname = h
	}
	if strings.EqualFold(hostname, "localhost") {
		return true
	}
	if ip := net.ParseIP(hostname); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

func (h *Handler) claimDelivery(ctx context.Context, scopeID, dedupeKey string, now time.Time) (deliveryClaimStatus, deliveryReceipt, error) {
	if h.dedupeRepo == nil {
		return deliveryClaimAcquired, deliveryReceipt{}, nil
	}
	if claimer, ok := h.dedupeRepo.(deliveryDedupeClaimer); ok {
		return claimer.ClaimDelivery(ctx, scopeID, dedupeKey, now, h.dedupeTTL)
	}
	if existing, found := h.lookupDeliveryReceipt(ctx, dedupeKey); found {
		return deliveryClaimDuplicate, existing, nil
	}
	return deliveryClaimAcquired, deliveryReceipt{}, nil
}

func (h *Handler) completeDelivery(ctx context.Context, scopeID, dedupeKey string, receipt deliveryReceipt) {
	if h.dedupeRepo == nil {
		return
	}
	persistCtx, cancel := detachedPersistContext(ctx)
	defer cancel()
	if claimer, ok := h.dedupeRepo.(deliveryDedupeClaimer); ok {
		_ = claimer.CompleteDelivery(persistCtx, scopeID, dedupeKey, receipt, h.dedupeTTL)
		return
	}
	h.saveDeliveryReceipt(persistCtx, dedupeKey, receipt)
}

func (h *Handler) releaseDelivery(ctx context.Context, scopeID, dedupeKey string) {
	if h.dedupeRepo == nil {
		return
	}
	releaseCtx, cancel := detachedPersistContext(ctx)
	defer cancel()
	if claimer, ok := h.dedupeRepo.(deliveryDedupeClaimer); ok {
		_ = claimer.ReleaseDelivery(releaseCtx, scopeID, dedupeKey)
		return
	}
	_ = h.dedupeRepo.Delete(releaseCtx, dedupeKey)
}

func (h *Handler) lookupDeliveryReceipt(ctx context.Context, dedupeKey string) (deliveryReceipt, bool) {
	if h.dedupeRepo == nil {
		return deliveryReceipt{}, false
	}
	rec, err := h.dedupeRepo.Get(ctx, dedupeKey)
	if err != nil {
		return deliveryReceipt{}, false
	}
	now := h.clock.Now().UTC()
	if !rec.ExpiresAt.IsZero() && !now.Before(rec.ExpiresAt) {
		return deliveryReceipt{}, false
	}
	var out deliveryReceipt
	if err := json.Unmarshal(rec.Body, &out); err != nil {
		return deliveryReceipt{}, false
	}
	return out, true
}

func (h *Handler) saveDeliveryReceipt(ctx context.Context, dedupeKey string, receipt deliveryReceipt) {
	if h.dedupeRepo == nil {
		return
	}
	raw, err := json.Marshal(receipt)
	if err != nil {
		return
	}
	now := h.clock.Now().UTC()
	acct, _ := ports.RequireAccount(ctx)
	_ = h.dedupeRepo.Put(ctx, httpx.IdempotencyRecord{
		ID:         dedupeKey,
		AccountID:  acct,
		Key:        dedupeKey,
		Method:     http.MethodPost,
		Path:       dedupeKey,
		StatusCode: http.StatusOK,
		Body:       raw,
		CreatedAt:  now,
		ExpiresAt:  now.Add(h.dedupeTTL),
	})
}

func (h *Handler) getWebhookByRoutine(ctx context.Context, routineID string) (storeroutines.WebhookEndpoint, error) {
	if br, ok := h.webhooks.(webhookEndpointByRoutine); ok {
		return br.GetByRoutine(ctx, routineID)
	}
	var cursor string
	for {
		page, err := h.webhooks.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  100,
			Filter: map[string]string{"routine_id": routineID},
		})
		if err != nil {
			return storeroutines.WebhookEndpoint{}, err
		}
		for _, ep := range page.Items {
			if ep.RoutineID == routineID {
				return ep, nil
			}
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	return storeroutines.WebhookEndpoint{}, ports.ErrNotFound
}

func (h *Handler) lockDelivery(key string) func() {
	h.deliveryMu.Lock()
	entry, ok := h.deliveryLocks[key]
	if !ok {
		entry = &deliveryLockEntry{}
		h.deliveryLocks[key] = entry
	}
	entry.refs++
	h.deliveryMu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		h.deliveryMu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(h.deliveryLocks, key)
		}
		h.deliveryMu.Unlock()
	}
}

func (h *Handler) logOutcome(ctx context.Context, accountID, botID, runID, outcome string) {
	if h == nil || h.logger == nil {
		return
	}
	h.logger.InfoContext(ctx, LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	)
}

func deriveWebhookEventID(r *http.Request, paramIdemKey *gen.IdempotencyKey, body []byte, providerTS *time.Time) (string, *httpx.Problem) {
	rawIdem := ""
	if r != nil {
		rawIdem = r.Header.Get(httpx.HeaderIdempotencyKey)
	}
	if rawIdem == "" && paramIdemKey != nil {
		rawIdem = *paramIdemKey
	}
	if strings.TrimSpace(rawIdem) != "" {
		if !isValidIdempotencyKey(rawIdem) {
			return "", &httpx.Problem{
				Type:    httpx.DefaultProblemType,
				Title:   http.StatusText(http.StatusBadRequest),
				Status:  http.StatusBadRequest,
				Code:    httpx.CodeInvalidRequest,
				Detail:  "Idempotency-Key must be 1 to 128 printable ASCII characters",
				Pointer: "/header/Idempotency-Key",
			}
		}
		return strings.TrimSpace(rawIdem), nil
	}
	if r != nil {
		if delivery := strings.TrimSpace(r.Header.Get(HeaderDelivery)); delivery != "" && isValidIdempotencyKey(delivery) {
			return delivery, nil
		}
	}
	sum := sha256.Sum256(body)
	if providerTS != nil && !providerTS.IsZero() {
		return "sha256:" + hex.EncodeToString(sum[:]) + ":ts:" + providerTS.UTC().Truncate(time.Minute).Format("20060102T1504Z"), nil
	}
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

func resolveTenantContext(ctx context.Context) (context.Context, string, bool) {
	if acct, err := ports.RequireAccount(ctx); err == nil && strings.TrimSpace(acct) != "" {
		return ctx, strings.TrimSpace(acct), true
	}
	if p, ok := authzenforcer.PrincipalFromContext(ctx); ok && strings.TrimSpace(p.AccountID) != "" {
		acct := strings.TrimSpace(p.AccountID)
		return ports.WithAccount(ctx, acct), acct, true
	}
	return ctx, "", false
}

func stampResponseHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set(buildinfo.HeaderVersion, buildinfo.FullVersion())
	w.Header().Set(buildinfo.HeaderCommit, buildinfo.Commit())
}

func normalizeMediaType(raw, fallback string) string {
	ct := strings.TrimSpace(raw)
	if ct == "" {
		return fallback
	}
	if semi := strings.IndexByte(ct, ';'); semi >= 0 {
		ct = strings.TrimSpace(ct[:semi])
	}
	if ct == "" {
		return fallback
	}
	return strings.ToLower(ct)
}

func isValidIdempotencyKey(raw string) bool {
	key := strings.TrimSpace(raw)
	if key == "" || len(key) > httpx.MaxIdempotencyKeyLength {
		return false
	}
	for i := 0; i < len(key); i++ {
		if key[i] < 0x20 || key[i] > 0x7e {
			return false
		}
	}
	return true
}

func toFireRoutine(r storeroutines.Routine) fire.Routine {
	return fire.Routine{
		ID:            r.ID,
		AccountID:     r.AccountID,
		BotID:         r.BotID,
		Name:          r.Name,
		Instruction:   r.Instruction,
		Model:         json.RawMessage(r.Model.Clone()),
		Enabled:       r.Enabled,
		RememberItems: r.RememberItems,
		Retry:         r.Retry,
		Version:       r.Version,
	}
}

func toFireTrigger(t storeroutines.RoutineTrigger) fire.Trigger {
	spec := json.RawMessage(t.Spec.Clone())
	if len(spec) == 0 {
		spec = json.RawMessage(`{}`)
	}
	return fire.Trigger{
		ID:        t.ID,
		AccountID: t.AccountID,
		RoutineID: t.RoutineID,
		Kind:      fire.TriggerKind(t.Kind),
		Spec:      spec,
	}
}

func strPtr(s string) *string { return &s }

func strPtrNonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// --- Bounded In-Memory Record Repo (for Delivery Dedupe & Rotate Idempotency) ---

type nonTransientRecordRepo struct {
	inner ports.Repo[httpx.IdempotencyRecord]
}

func (r *nonTransientRecordRepo) Get(ctx context.Context, id string) (httpx.IdempotencyRecord, error) {
	return r.inner.Get(ctx, id)
}

func (r *nonTransientRecordRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[httpx.IdempotencyRecord], error) {
	return r.inner.List(ctx, opts)
}

func (r *nonTransientRecordRepo) Put(ctx context.Context, v httpx.IdempotencyRecord) error {
	if v.StatusCode >= 500 || v.StatusCode == http.StatusTooManyRequests {
		return nil
	}
	return r.inner.Put(ctx, v)
}

func (r *nonTransientRecordRepo) Delete(ctx context.Context, id string) error {
	return r.inner.Delete(ctx, id)
}

type memoryRecordRepo struct {
	mu         sync.RWMutex
	clock      ports.Clock
	maxEntries int
	total      int
	records    map[string]map[string]httpx.IdempotencyRecord
}

func newMemoryRecordRepo(clk ports.Clock, maxEntries int) *memoryRecordRepo {
	if clk == nil {
		clk = ports.RealClock{}
	}
	if maxEntries <= 0 {
		maxEntries = defaultMaxDedupeEntries
	}
	return &memoryRecordRepo{
		clock:      clk,
		maxEntries: maxEntries,
		records:    make(map[string]map[string]httpx.IdempotencyRecord),
	}
}

func (m *memoryRecordRepo) isExpired(rec httpx.IdempotencyRecord, now time.Time) bool {
	return !rec.ExpiresAt.IsZero() && !now.Before(rec.ExpiresAt)
}

func (m *memoryRecordRepo) pruneExpiredLocked(now time.Time) {
	for acct, byID := range m.records {
		for id, rec := range byID {
			if m.isExpired(rec, now) {
				delete(byID, id)
				m.total--
			}
		}
		if len(byID) == 0 {
			delete(m.records, acct)
		}
	}
}

func (m *memoryRecordRepo) evictOldestLocked() {
	var (
		victimAcct string
		victimID   string
		victimRec  httpx.IdempotencyRecord
		found      bool
	)
	for acct, byID := range m.records {
		for id, rec := range byID {
			if !found || rec.CreatedAt.Before(victimRec.CreatedAt) {
				victimAcct = acct
				victimID = id
				victimRec = rec
				found = true
			}
		}
	}
	if found {
		delete(m.records[victimAcct], victimID)
		m.total--
		if len(m.records[victimAcct]) == 0 {
			delete(m.records, victimAcct)
		}
	}
}

func (m *memoryRecordRepo) Get(ctx context.Context, id string) (httpx.IdempotencyRecord, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return httpx.IdempotencyRecord{}, err
	}
	now := m.clock.Now().UTC()
	m.mu.RLock()
	rec, ok := m.records[acct][id]
	m.mu.RUnlock()
	if !ok {
		return httpx.IdempotencyRecord{}, ports.ErrNotFound
	}
	if m.isExpired(rec, now) {
		m.mu.Lock()
		if cur, exists := m.records[acct][id]; exists && m.isExpired(cur, now) {
			delete(m.records[acct], id)
			m.total--
			if len(m.records[acct]) == 0 {
				delete(m.records, acct)
			}
		}
		m.mu.Unlock()
		return httpx.IdempotencyRecord{}, ports.ErrNotFound
	}
	return httpx.CloneIdempotencyRecord(rec), nil
}

func (m *memoryRecordRepo) List(ctx context.Context, _ ports.ListOpts) (ports.Page[httpx.IdempotencyRecord], error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Page[httpx.IdempotencyRecord]{}, err
	}
	now := m.clock.Now().UTC()
	m.mu.RLock()
	defer m.mu.RUnlock()
	items := make([]httpx.IdempotencyRecord, 0, len(m.records[acct]))
	for _, rec := range m.records[acct] {
		if !m.isExpired(rec, now) {
			items = append(items, httpx.CloneIdempotencyRecord(rec))
		}
	}
	return ports.Page[httpx.IdempotencyRecord]{Items: items}, nil
}

func (m *memoryRecordRepo) Put(ctx context.Context, v httpx.IdempotencyRecord) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	now := m.clock.Now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	if byID := m.records[acct]; byID != nil {
		if _, exists := byID[v.ID]; exists {
			byID[v.ID] = httpx.CloneIdempotencyRecord(v)
			return nil
		}
	}
	if m.total >= m.maxEntries {
		m.pruneExpiredLocked(now)
	}
	for m.total >= m.maxEntries {
		m.evictOldestLocked()
	}
	if m.records[acct] == nil {
		m.records[acct] = make(map[string]httpx.IdempotencyRecord)
	}
	m.records[acct][v.ID] = httpx.CloneIdempotencyRecord(v)
	m.total++
	return nil
}

func (m *memoryRecordRepo) Delete(ctx context.Context, id string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if byID := m.records[acct]; byID != nil {
		if _, exists := byID[id]; exists {
			delete(byID, id)
			m.total--
			if len(byID) == 0 {
				delete(m.records, acct)
			}
		}
	}
	return nil
}

// --- Server Composition & hugo-cloud WireApp ---

// ingressServer wraps a base gen.ServerInterface to serve the four RTN-WEBHOOK
// endpoints while delegating all other OpenAPI operations to base.
type ingressServer struct {
	gen.ServerInterface
	handler *Handler

	base gen.ServerInterface
	app  *app.App
	once sync.Once
}

// WrapServer composes h onto base so GetRoutineWebhook, RotateRoutineWebhook,
// ReceiveWebhook, and ReceiveInboundEmail are served by h while all other
// operations delegate to base (defaulting to gen.Unimplemented{}).
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newIngressServer(base, h, nil)
	s.resolve()
	return s
}

func newIngressServer(base gen.ServerInterface, h *Handler, a *app.App) *ingressServer {
	if prev, ok := base.(*ingressServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	return &ingressServer{handler: h, base: base, app: a}
}

func (s *ingressServer) resolve() {
	s.once.Do(func() {
		switch {
		case s.base != nil:
			s.ServerInterface = s.base
		case s.app != nil && s.app.StrictServer != nil:
			s.ServerInterface = gen.NewStrictHandlerWithOptions(s.app.StrictServer, s.app.StrictMiddlewares, gen.StrictHTTPServerOptions{
				RequestErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
					httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
				},
				ResponseErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
					httpx.FromError(w, r, err)
				},
			})
		default:
			s.ServerInterface = gen.Unimplemented{}
		}
	})
}

func (s *ingressServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *ingressServer) GetRoutineWebhook(w http.ResponseWriter, r *http.Request, routineId string) {
	s.handler.GetRoutineWebhook(w, r, routineId)
}

func (s *ingressServer) RotateRoutineWebhook(w http.ResponseWriter, r *http.Request, routineId string, params gen.RotateRoutineWebhookParams) {
	s.handler.RotateRoutineWebhook(w, r, routineId, params)
}

func (s *ingressServer) ReceiveWebhook(w http.ResponseWriter, r *http.Request, endpointId string, params gen.ReceiveWebhookParams) {
	s.handler.ReceiveWebhook(w, r, endpointId, params)
}

func (s *ingressServer) ReceiveInboundEmail(w http.ResponseWriter, r *http.Request, params gen.ReceiveInboundEmailParams) {
	s.handler.ReceiveInboundEmail(w, r, params)
}

// WireApp wires the routines store, cloud routine dispatcher, HMAC inbound mail
// verifier, bot address resolver, and the four RTN-WEBHOOK HTTP handlers into
// hugo-cloud's API App from `cmd/hugo-cloud/wire.go`.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}

	rawCore, ok := a.Repos.Lookup("core.store")
	if !ok {
		return
	}
	core, ok := rawCore.(*corestore.Store)
	if !ok || core == nil || core.DB() == nil {
		return
	}

	rtnDialect := storeroutines.DialectPostgres
	botDialect := storebots.DialectPostgres
	devDialect := devices.DialectPostgres
	if core.Dialect() == corestore.DialectSQLite {
		rtnDialect = storeroutines.DialectSQLite
		botDialect = storebots.DialectSQLite
		devDialect = devices.DialectSQLite
	}

	rtnStore := resolveRoutinesStore(a, core, rtnDialect)
	if rtnStore == nil {
		return
	}

	botStore := resolveBotsStore(a, core, botDialect)
	devStore := resolveDevicesStore(a, core, devDialect)

	blobStore := a.Blobs
	if blobStore == nil {
		blobStore = newMemoryBlobs(a.Clock)
		a.Blobs = blobStore
	}

	var blobMeta BlobMetaStore
	var commands ports.Commands = a.Commands
	var leases cloud.LeaseResolver = cloud.LeaseResolverFunc(func(context.Context, string) (cloud.LeaseHolder, error) {
		return cloud.LeaseHolder{}, cloud.ErrNoLeaseHolder
	})
	if devStore != nil {
		blobMeta = devStore.Blobs
		if commands == nil {
			commands = lease.NewCommandAdapter(devStore.Commands)
		}
		leases = &deviceLeaseResolver{
			leases:  devStore.BotLeases,
			devices: devStore.Devices,
			clock:   a.Clock,
		}
	}
	if commands == nil {
		commands = &noopCommands{}
	}

	dispatcher := resolveDispatcher(a, rtnStore, leases, commands)
	if dispatcher == nil {
		return
	}

	sealer := resolveSealer(a)
	if sealer == nil {
		return
	}
	mailVerifier := resolveMailVerifier(a)

	var botAddrResolver BotAddressResolver
	if rawRes, ok := a.Repos.Lookup("routines.bot_address_resolver"); ok {
		if r, ok := rawRes.(BotAddressResolver); ok && r != nil {
			botAddrResolver = r
		}
	}
	if botAddrResolver == nil && botStore != nil {
		botAddrResolver = NewStoreBotAddressResolver(core.Accounts(), botStore.Bots())
	}

	var secretResolver SecretResolver
	if rawSR, ok := a.Repos.Lookup("routines.webhook_secret_resolver"); ok {
		if sr, ok := rawSR.(SecretResolver); ok {
			secretResolver = sr
		}
	}

	dedupeRepo := resolveDeliveryDedupe(a, core)

	h, err := NewHandler(Config{
		Routines:              rtnStore.Routines(),
		Triggers:              rtnStore.Triggers(),
		Webhooks:              rtnStore.Webhooks(),
		EndpointLookup:        NewStoreEndpointLookup(core.Accounts(), rtnStore.Webhooks()),
		InboundEmails:         rtnStore.InboundEmails(),
		MailVerifier:          mailVerifier,
		BotAddresses:          botAddrResolver,
		Blobs:                 blobStore,
		BlobMeta:              blobMeta,
		Dispatcher:            dispatcher,
		Sealer:                sealer,
		SecretResolver:        secretResolver,
		DeliveryDedupeRepo:    dedupeRepo,
		RotateIdempotencyRepo: a.Repos.Idempotency,
		BaseURL:               resolveBaseURL(a),
		Clock:                 a.Clock,
		Logger:                a.Logger,
	})
	if err != nil {
		logWireFailure(a.Logger, "wire_handler_failed")
		return
	}

	a.Repos.Register("routines.ingress", h)
	srv := newIngressServer(a.Server, h, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
}

func resolveRoutinesStore(a *app.App, core *corestore.Store, dialect storeroutines.Dialect) *storeroutines.Store {
	if raw, ok := a.Repos.Lookup("routines.store"); ok {
		if s, ok := raw.(*storeroutines.Store); ok && s != nil {
			return s
		}
	}
	s, err := storeroutines.NewFromGORM(dialect, core.DB(), storeroutines.WithLogger(a.Logger))
	if err != nil {
		logWireFailure(a.Logger, "wire_routines_store_failed")
		return nil
	}
	a.Repos.Register("routines.store", s)
	return s
}

func resolveBotsStore(a *app.App, core *corestore.Store, dialect storebots.Dialect) *storebots.Store {
	if raw, ok := a.Repos.Lookup("bots.store"); ok {
		if s, ok := raw.(*storebots.Store); ok && s != nil {
			return s
		}
	}
	s, err := storebots.New(core.DB(), dialect, storebots.WithLogger(a.Logger), storebots.WithClock(a.Clock))
	if err != nil {
		logWireFailure(a.Logger, "wire_bots_store_failed")
		return nil
	}
	a.Repos.Register("bots.store", s)
	return s
}

func resolveDevicesStore(a *app.App, core *corestore.Store, dialect devices.Dialect) *devices.Store {
	if raw, ok := a.Repos.Lookup("devices.store"); ok {
		if s, ok := raw.(*devices.Store); ok && s != nil {
			return s
		}
	}
	s, err := devices.NewStore(core.DB(), dialect, devices.WithLogger(a.Logger), devices.WithClock(a.Clock))
	if err != nil {
		return nil
	}
	a.Repos.Register("devices.store", s)
	return s
}

func resolveDispatcher(a *app.App, rtnStore *storeroutines.Store, leases cloud.LeaseResolver, commands ports.Commands) FireDispatcher {
	if raw, ok := a.Repos.Lookup("routines.dispatcher"); ok {
		if d, ok := raw.(FireDispatcher); ok && d != nil {
			return d
		}
	}
	disp, err := cloud.NewDispatcher(cloud.DispatcherConfig{
		Runs:     &routineRunStoreAdapter{repo: rtnStore.Runs()},
		Leases:   leases,
		Commands: commands,
		Bus:      a.Bus,
		Clock:    a.Clock,
		Logger:   a.Logger,
	})
	if err != nil {
		logWireFailure(a.Logger, "wire_dispatcher_failed")
		return nil
	}
	a.Repos.Register("routines.dispatcher", disp)
	return disp
}

func resolveSealer(a *app.App) *SecretSealer {
	if raw, ok := a.Repos.Lookup("routines.webhook_sealer"); ok {
		if s, ok := raw.(*SecretSealer); ok && s != nil {
			return s
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var (
		sealer *SecretSealer
		err    error
	)
	switch {
	case func() bool {
		if v := resolveAppSecret(ctx, a, secretWebhookSealingKey, envWebhookSealingKey); v != "" {
			sealer, err = newSecretSealerFromKeyRing(v, sealerPurposeDirect)
			return true
		}
		return false
	}():
	case func() bool {
		if v := resolveAppSecret(ctx, a, secretKMSKeyData); v != "" && !isPublicKMSResourceName(v) {
			sealer, err = newSecretSealerFromKeyRing(v, sealerPurposeFromKMS)
			return true
		}
		return false
	}():
	case func() bool {
		if v := resolveAppSecret(ctx, a, secretSessionSigningKey); v != "" {
			sealer, err = newSecretSealerFromKeyRing(v, sealerPurposeFromSession)
			return true
		}
		return false
	}():
	default:
		env := strings.ToLower(strings.TrimSpace(a.Config.Env))
		if env != "" && env != "local" && env != "test" {
			logWireFailure(a.Logger, "wire_sealer_missing_key")
			a.AddReadinessCheck("routines.webhook_sealer", func(context.Context) error {
				return errors.New("routines/ingress: webhook sealing key unavailable (configure WEBHOOK_SEALING_KEY or KMS_KEY_DATA)")
			})
			return nil
		}
		if a.Logger != nil {
			a.Logger.Warn(LogEvent,
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "wire_sealer_ephemeral_fallback"),
			)
		}
		sealer, err = NewSecretSealer(nil)
	}
	if err != nil {
		logWireFailure(a.Logger, "wire_sealer_failed")
		return nil
	}
	a.Repos.Register("routines.webhook_sealer", sealer)
	return sealer
}

func resolveMailVerifier(a *app.App) ports.InboundMailVerifier {
	if raw, ok := a.Repos.Lookup("mail.inbound_verifier"); ok {
		if v, ok := raw.(ports.InboundMailVerifier); ok && v != nil {
			return v
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	secret := resolveAppSecret(ctx, a, envInboundMailSecret)
	v := NewHMACInboundMailVerifier(secret)
	a.Repos.Register("mail.inbound_verifier", v)
	return v
}

func logWireFailure(logger *slog.Logger, outcome string) {
	if logger == nil {
		return
	}
	logger.Error(LogEvent,
		slog.String("account_id", ""),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
}

// --- Store Adapters for WireApp ---

// StoreEndpointLookup resolves a public webhook endpoint ID across tenant
// accounts using tenant-scoped WebhookEndpointRepo.Get calls (preserving RLS).
type StoreEndpointLookup struct {
	accounts *corestore.AccountRepo
	webhooks WebhookEndpointStore

	mu    sync.RWMutex
	cache map[string]string // endpointID -> accountID hint
}

// NewStoreEndpointLookup builds an RLS-safe EndpointLookup over accounts and
// tenant-scoped webhook endpoints.
func NewStoreEndpointLookup(accounts *corestore.AccountRepo, webhooks WebhookEndpointStore) *StoreEndpointLookup {
	return &StoreEndpointLookup{
		accounts: accounts,
		webhooks: webhooks,
		cache:    make(map[string]string),
	}
}

// LookupEndpoint resolves endpointID to its tenant-owned WebhookEndpoint row.
func (l *StoreEndpointLookup) LookupEndpoint(ctx context.Context, endpointID string) (storeroutines.WebhookEndpoint, error) {
	if l == nil || l.accounts == nil || l.webhooks == nil {
		return storeroutines.WebhookEndpoint{}, ports.ErrNotFound
	}
	l.mu.RLock()
	cachedAcct := l.cache[endpointID]
	l.mu.RUnlock()

	if cachedAcct != "" {
		ep, err := l.webhooks.Get(ports.WithAccount(ctx, cachedAcct), endpointID)
		if err == nil {
			return ep, nil
		}
		if !errors.Is(err, ports.ErrNotFound) {
			return storeroutines.WebhookEndpoint{}, err
		}
		l.mu.Lock()
		delete(l.cache, endpointID)
		l.mu.Unlock()
	}

	var cursor string
	for {
		page, err := l.accounts.List(ctx, ports.ListOpts{Cursor: cursor, Limit: 100})
		if err != nil {
			return storeroutines.WebhookEndpoint{}, err
		}
		for _, acct := range page.Items {
			ep, err := l.webhooks.Get(ports.WithAccount(ctx, acct.ID), endpointID)
			if err == nil {
				l.mu.Lock()
				if len(l.cache) >= defaultMaxDedupeEntries {
					clear(l.cache)
				}
				l.cache[endpointID] = acct.ID
				l.mu.Unlock()
				return ep, nil
			}
			if !errors.Is(err, ports.ErrNotFound) {
				return storeroutines.WebhookEndpoint{}, err
			}
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	return storeroutines.WebhookEndpoint{}, ports.ErrNotFound
}

// routineRunStoreAdapter adapts *storeroutines.RoutineRunRepo to cloud.RunStore.
type routineRunStoreAdapter struct {
	repo *storeroutines.RoutineRunRepo
}

func (a *routineRunStoreAdapter) ClaimFire(ctx context.Context, run fire.RoutineRun) (bool, error) {
	return a.repo.ClaimFire(ctx, fromFireRun(run))
}

func (a *routineRunStoreAdapter) Get(ctx context.Context, fireID string) (fire.RoutineRun, error) {
	row, err := a.repo.Get(ctx, fireID)
	if err != nil {
		return fire.RoutineRun{}, err
	}
	return toFireRun(row), nil
}

func (a *routineRunStoreAdapter) List(ctx context.Context, opts ports.ListOpts) (ports.Page[fire.RoutineRun], error) {
	page, err := a.repo.List(ctx, opts)
	if err != nil {
		return ports.Page[fire.RoutineRun]{}, err
	}
	items := make([]fire.RoutineRun, len(page.Items))
	for i, row := range page.Items {
		items[i] = toFireRun(row)
	}
	return ports.Page[fire.RoutineRun]{Items: items, NextCursor: page.NextCursor}, nil
}

func (a *routineRunStoreAdapter) Put(ctx context.Context, run fire.RoutineRun) error {
	return a.repo.Put(ctx, fromFireRun(run))
}

func toFireRun(r storeroutines.RoutineRun) fire.RoutineRun {
	return fire.RoutineRun{
		FireID:      r.FireID,
		AccountID:   r.AccountID,
		RoutineID:   r.RoutineID,
		TriggerID:   r.TriggerID,
		ScheduledAt: r.ScheduledAt,
		Status:      fire.RunStatus(r.Status),
		RunID:       r.RunID,
		DeviceID:    r.DeviceID,
		CreatedAt:   r.CreatedAt,
	}
}

func fromFireRun(r fire.RoutineRun) storeroutines.RoutineRun {
	return storeroutines.RoutineRun{
		FireID:      r.FireID,
		AccountID:   r.AccountID,
		RoutineID:   r.RoutineID,
		TriggerID:   r.TriggerID,
		ScheduledAt: r.ScheduledAt,
		Status:      string(r.Status),
		RunID:       r.RunID,
		DeviceID:    r.DeviceID,
		CreatedAt:   r.CreatedAt,
	}
}

// deviceLeaseResolver resolves active bot leases from devices.BotLeaseRepo.
type deviceLeaseResolver struct {
	leases  *devices.BotLeaseRepo
	devices *devices.DeviceRepo
	clock   ports.Clock
}

func (r *deviceLeaseResolver) ResolveLeaseHolder(ctx context.Context, botID string) (cloud.LeaseHolder, error) {
	if r == nil || r.leases == nil {
		return cloud.LeaseHolder{}, cloud.ErrNoLeaseHolder
	}
	l, err := r.leases.Get(ctx, botID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return cloud.LeaseHolder{}, cloud.ErrNoLeaseHolder
		}
		return cloud.LeaseHolder{}, err
	}
	clk := r.clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	if !l.ExpiresAt.After(clk.Now().UTC()) {
		return cloud.LeaseHolder{}, cloud.ErrNoLeaseHolder
	}
	holder := cloud.LeaseHolder{
		BotID:     l.BotID,
		AccountID: l.AccountID,
		DeviceID:  l.DeviceID,
		Fence:     l.Fence,
		ExpiresAt: l.ExpiresAt,
		Reachable: true,
	}
	if r.devices != nil {
		if dev, devErr := r.devices.GetActive(ctx, l.DeviceID); devErr == nil {
			holder.DeviceKind = dev.Kind
		} else if errors.Is(devErr, ports.ErrNotFound) {
			holder.Reachable = false
		}
	}
	return holder, nil
}

type noopCommands struct{}

func (*noopCommands) Enqueue(context.Context, string, string, json.RawMessage) (ports.Command, error) {
	return ports.Command{}, ports.ErrProviderUnavailable
}

// memoryBlobs is a minimal in-process ports.Blobs fallback used only when
// WireApp runs without blobs.WireApp pre-populating a.Blobs.
type memoryBlobs struct {
	mu    sync.RWMutex
	clock ports.Clock
	data  map[string]map[string]memBlobEntry
}

type memBlobEntry struct {
	body []byte
	info ports.BlobInfo
}

func newMemoryBlobs(clk ports.Clock) *memoryBlobs {
	if clk == nil {
		clk = ports.RealClock{}
	}
	return &memoryBlobs{
		clock: clk,
		data:  make(map[string]map[string]memBlobEntry),
	}
}

func (b *memoryBlobs) Put(ctx context.Context, r io.Reader, contentType string) (ports.BlobInfo, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.BlobInfo{}, err
	}
	raw, err := io.ReadAll(r)
	if err != nil {
		return ports.BlobInfo{}, err
	}
	sum := sha256.Sum256(raw)
	shaHex := hex.EncodeToString(sum[:])
	info := ports.BlobInfo{
		SHA256:      shaHex,
		Size:        int64(len(raw)),
		ContentType: contentType,
		CreatedAt:   b.clock.Now().UTC(),
	}
	b.mu.Lock()
	if b.data[acct] == nil {
		b.data[acct] = make(map[string]memBlobEntry)
	}
	b.data[acct][shaHex] = memBlobEntry{body: raw, info: info}
	b.mu.Unlock()
	return info, nil
}

func (b *memoryBlobs) Get(ctx context.Context, sha string) (io.ReadCloser, ports.BlobInfo, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, ports.BlobInfo{}, err
	}
	b.mu.RLock()
	entry, ok := b.data[acct][sha]
	b.mu.RUnlock()
	if !ok {
		return nil, ports.BlobInfo{}, ports.ErrNotFound
	}
	cp := make([]byte, len(entry.body))
	copy(cp, entry.body)
	return io.NopCloser(bytes.NewReader(cp)), entry.info, nil
}

func (b *memoryBlobs) Stat(ctx context.Context, sha string) (ports.BlobInfo, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.BlobInfo{}, err
	}
	b.mu.RLock()
	entry, ok := b.data[acct][sha]
	b.mu.RUnlock()
	if !ok {
		return ports.BlobInfo{}, ports.ErrNotFound
	}
	return entry.info, nil
}

func (b *memoryBlobs) Exists(ctx context.Context, sha string) (bool, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return false, err
	}
	b.mu.RLock()
	_, ok := b.data[acct][sha]
	b.mu.RUnlock()
	return ok, nil
}

func (b *memoryBlobs) SignedUploadURL(ctx context.Context, req ports.SignedUploadRequest) (ports.SignedURL, error) {
	if _, err := ports.RequireAccount(ctx); err != nil {
		return ports.SignedURL{}, err
	}
	return ports.SignedURL{
		URL:       "memory://blobs/" + req.SHA256,
		Method:    http.MethodPut,
		ExpiresAt: b.clock.Now().UTC().Add(15 * time.Minute),
	}, nil
}

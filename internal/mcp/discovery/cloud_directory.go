package discovery

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const (
	// DirectoryFeedVersion is the canonical signed feed schema version.
	DirectoryFeedVersion = "1"

	directorySigningDomain = "hugo-known-connector-directory:v1"

	// DefaultDirectoryCacheTTL bounds how long a verified feed is cached before refresh.
	DefaultDirectoryCacheTTL = 5 * time.Minute

	maxClockSkew = 5 * time.Minute
)

// DirectoryEntry describes a single HuGo-verified connector entry in a signed
// known_connector_directory feed.
type DirectoryEntry struct {
	Domain           string                      `json:"domain"`
	VendorName       string                      `json:"vendor_name"`
	ConnectorKind    prodcap.ConnectorKind       `json:"connector_kind"`
	EndpointURL      string                      `json:"endpoint_url"`
	Transport        prodcap.ConnectorTransport  `json:"transport"`
	AuthMethod       prodcap.ConnectorAuthMethod `json:"auth_method"`
	TrustTier        prodcap.ConnectorTrustTier  `json:"trust_tier"`
	Capabilities     []string                    `json:"capabilities,omitempty"`
	DocumentationURL string                      `json:"documentation_url,omitempty"`
	TTLSeconds       int                         `json:"ttl_seconds,omitempty"`
	Metadata         map[string]any              `json:"metadata,omitempty"`
}

// DirectoryPayload is the canonical signed payload inside SignedDirectoryFeed.
type DirectoryPayload struct {
	Entries []DirectoryEntry `json:"entries"`
}

// SignedDirectoryFeed is the Ed25519-signed envelope fetched from HuGo's Cloud
// Known Connector Directory (docs/spec/INTEGRATIONS.md, D-053).
type SignedDirectoryFeed struct {
	Version   string          `json:"version"`
	KeyID     string          `json:"key_id"`
	IssuedAt  time.Time       `json:"issued_at"`
	ExpiresAt time.Time       `json:"expires_at"`
	Payload   json.RawMessage `json:"payload"`
	Signature string          `json:"signature"`
}

// DirectoryFeedSource supplies raw SignedDirectoryFeed bytes (HTTP fetcher,
// local fixture reader, or in-memory test source).
type DirectoryFeedSource func(ctx context.Context) ([]byte, error)

// ParseEd25519PrivateKey parses a 32-byte seed (64-char hex or base64) or a
// 64-byte Ed25519 private key (128-char hex or base64), matching the
// HUGO_DIRECTORY_SIGNING_KEY secret format.
func ParseEd25519PrivateKey(raw string) (ed25519.PrivateKey, error) {
	b, err := decodeKeyMaterial(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid Ed25519 private key encoding", ports.ErrInvalidInput)
	}
	switch len(b) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(b), nil
	case ed25519.PrivateKeySize:
		return ed25519.PrivateKey(b), nil
	default:
		return nil, fmt.Errorf("%w: Ed25519 private key must be %d or %d bytes, got %d", ports.ErrInvalidInput, ed25519.SeedSize, ed25519.PrivateKeySize, len(b))
	}
}

// ParseEd25519PublicKey parses a 32-byte Ed25519 public key from hex or base64
// (matching HUGO_DIRECTORY_VERIFY_PUBKEY).
func ParseEd25519PublicKey(raw string) (ed25519.PublicKey, error) {
	b, err := decodeKeyMaterial(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid Ed25519 public key encoding", ports.ErrInvalidInput)
	}
	if len(b) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("%w: Ed25519 public key must be %d bytes, got %d", ports.ErrInvalidInput, ed25519.PublicKeySize, len(b))
	}
	return ed25519.PublicKey(b), nil
}

func decodeKeyMaterial(raw string) ([]byte, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, errors.New("empty key")
	}
	if b, err := hex.DecodeString(s); err == nil {
		return b, nil
	}
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	} {
		if b, err := enc.DecodeString(s); err == nil {
			return b, nil
		}
	}
	return nil, errors.New("not valid hex or base64")
}

// SignDirectoryFeed constructs a deterministically signed Ed25519 directory feed.
// The signature binds version, key_id, issued_at, expires_at, and sha256(payload).
func SignDirectoryFeed(priv ed25519.PrivateKey, keyID string, issuedAt, expiresAt time.Time, payload DirectoryPayload) (SignedDirectoryFeed, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return SignedDirectoryFeed{}, fmt.Errorf("%w: invalid Ed25519 private key length", ports.ErrInvalidInput)
	}
	kid := strings.TrimSpace(keyID)
	if kid == "" {
		return SignedDirectoryFeed{}, fmt.Errorf("%w: key_id is required", ports.ErrInvalidInput)
	}
	issuedUTC := issuedAt.UTC().Truncate(time.Second)
	expiresUTC := expiresAt.UTC().Truncate(time.Second)
	if issuedUTC.IsZero() || expiresUTC.IsZero() || !expiresUTC.After(issuedUTC) {
		return SignedDirectoryFeed{}, fmt.Errorf("%w: expires_at must be after issued_at", ports.ErrInvalidInput)
	}

	rawPayload, err := json.Marshal(payload)
	if err != nil {
		return SignedDirectoryFeed{}, fmt.Errorf("marshal directory payload: %w", err)
	}

	feed := SignedDirectoryFeed{
		Version:   DirectoryFeedVersion,
		KeyID:     kid,
		IssuedAt:  issuedUTC,
		ExpiresAt: expiresUTC,
		Payload:   json.RawMessage(rawPayload),
	}
	msg, err := canonicalDirectorySigningInput(feed)
	if err != nil {
		return SignedDirectoryFeed{}, err
	}
	sig := ed25519.Sign(priv, msg)
	feed.Signature = base64.StdEncoding.EncodeToString(sig)
	return feed, nil
}

// VerifyDirectoryFeed verifies a SignedDirectoryFeed fail-closed:
//   - envelope version, key_id, timestamps, and non-empty payload required;
//   - key_id must exist in trustedKeys (wrong/unknown key -> ErrUntrustedKey);
//   - Ed25519 signature over canonical domain-separated input must verify (-> ErrInvalidSignature);
//   - feed must not be expired (`now.After(expires_at)`) or future-issued beyond skew (-> ErrDirectoryExpired);
//   - every entry's domain, trust tier, kind, transport, auth method, and endpoint URL are validated.
func VerifyDirectoryFeed(ctx context.Context, feed SignedDirectoryFeed, trustedKeys map[string]ed25519.PublicKey, now time.Time, urlOpts URLValidationOptions) (DirectoryPayload, error) {
	if strings.TrimSpace(feed.Version) != DirectoryFeedVersion {
		return DirectoryPayload{}, fmt.Errorf("%w: unsupported directory feed version %q", ErrInvalidSignature, feed.Version)
	}
	kid := strings.TrimSpace(feed.KeyID)
	if kid == "" {
		return DirectoryPayload{}, fmt.Errorf("%w: missing key_id", ErrUntrustedKey)
	}
	if len(trustedKeys) == 0 {
		return DirectoryPayload{}, fmt.Errorf("%w: no trusted directory public keys configured", ErrUntrustedKey)
	}
	pub, ok := trustedKeys[kid]
	if !ok || len(pub) != ed25519.PublicKeySize {
		return DirectoryPayload{}, fmt.Errorf("%w: key_id %q is not trusted", ErrUntrustedKey, kid)
	}
	if len(bytes.TrimSpace(feed.Payload)) == 0 {
		return DirectoryPayload{}, fmt.Errorf("%w: empty payload", ErrInvalidSignature)
	}
	if feed.IssuedAt.IsZero() || feed.ExpiresAt.IsZero() || !feed.ExpiresAt.After(feed.IssuedAt) {
		return DirectoryPayload{}, fmt.Errorf("%w: invalid issued_at/expires_at bounds", ErrDirectoryExpired)
	}

	sigBytes, err := decodeSignature(feed.Signature)
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return DirectoryPayload{}, fmt.Errorf("%w: malformed Ed25519 signature", ErrInvalidSignature)
	}

	msg, err := canonicalDirectorySigningInput(feed)
	if err != nil {
		return DirectoryPayload{}, fmt.Errorf("%w: invalid payload JSON: %v", ErrInvalidSignature, err)
	}
	if !ed25519.Verify(pub, msg, sigBytes) {
		return DirectoryPayload{}, fmt.Errorf("%w: Ed25519 verification failed for key_id %q", ErrInvalidSignature, kid)
	}

	checkNow := now.UTC()
	if checkNow.IsZero() {
		checkNow = time.Now().UTC()
	}
	if checkNow.After(feed.ExpiresAt.UTC()) {
		return DirectoryPayload{}, fmt.Errorf("%w: expired at %s", ErrDirectoryExpired, feed.ExpiresAt.UTC().Format(time.RFC3339))
	}
	if feed.IssuedAt.UTC().After(checkNow.Add(maxClockSkew)) {
		return DirectoryPayload{}, fmt.Errorf("%w: issued_at %s is in the future", ErrDirectoryExpired, feed.IssuedAt.UTC().Format(time.RFC3339))
	}

	var payload DirectoryPayload
	if err := json.Unmarshal(feed.Payload, &payload); err != nil {
		return DirectoryPayload{}, fmt.Errorf("%w: malformed directory payload JSON: %v", ErrInvalidSignature, err)
	}
	for i := range payload.Entries {
		if err := validateDirectoryEntry(ctx, &payload.Entries[i], urlOpts); err != nil {
			return DirectoryPayload{}, fmt.Errorf("directory entry[%d]: %w", i, err)
		}
	}
	return payload, nil
}

func canonicalDirectorySigningInput(feed SignedDirectoryFeed) ([]byte, error) {
	var compacted bytes.Buffer
	if err := json.Compact(&compacted, feed.Payload); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(compacted.Bytes())
	var b strings.Builder
	b.WriteString(directorySigningDomain)
	b.WriteByte('\n')
	b.WriteString("version=")
	b.WriteString(strings.TrimSpace(feed.Version))
	b.WriteByte('\n')
	b.WriteString("key_id=")
	b.WriteString(strings.TrimSpace(feed.KeyID))
	b.WriteByte('\n')
	b.WriteString("issued_at=")
	b.WriteString(feed.IssuedAt.UTC().Format(time.RFC3339))
	b.WriteByte('\n')
	b.WriteString("expires_at=")
	b.WriteString(feed.ExpiresAt.UTC().Format(time.RFC3339))
	b.WriteByte('\n')
	b.WriteString("payload_sha256=")
	b.WriteString(hex.EncodeToString(sum[:]))
	return []byte(b.String()), nil
}

func decodeSignature(raw string) ([]byte, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, errors.New("empty signature")
	}
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	} {
		if b, err := enc.DecodeString(s); err == nil {
			return b, nil
		}
	}
	return hex.DecodeString(s)
}

func validateDirectoryEntry(ctx context.Context, e *DirectoryEntry, urlOpts URLValidationOptions) error {
	normDomain, _, err := NormalizeDomainPattern(e.Domain)
	if err != nil {
		return err
	}
	e.Domain = normDomain
	e.VendorName = strings.TrimSpace(e.VendorName)
	if e.VendorName == "" {
		return fmt.Errorf("%w: vendor_name is required", ports.ErrInvalidInput)
	}
	if !e.ConnectorKind.Valid() {
		return fmt.Errorf("%w: invalid connector_kind %q", ports.ErrInvalidInput, e.ConnectorKind)
	}
	if !e.Transport.Valid() {
		return fmt.Errorf("%w: invalid transport %q", ports.ErrInvalidInput, e.Transport)
	}
	if !e.AuthMethod.Valid() {
		return fmt.Errorf("%w: invalid auth_method %q", ports.ErrInvalidInput, e.AuthMethod)
	}
	if !e.TrustTier.Valid() {
		return fmt.Errorf("%w: invalid trust_tier %q", ports.ErrInvalidInput, e.TrustTier)
	}
	u, err := ValidateEndpointURL(ctx, e.EndpointURL, urlOpts)
	if err != nil {
		return err
	}
	e.EndpointURL = u.String()
	return nil
}

// CloudDirectoryConfig configures a CloudDirectoryDetector.
type CloudDirectoryConfig struct {
	// FeedURL fetches the signed JSON feed over HTTPS (or local httptest when AllowPrivateForTest is set).
	FeedURL string
	// FeedSource optionally replaces HTTP fetching with an explicit byte source.
	FeedSource DirectoryFeedSource
	// TrustedKeys maps key_id -> Ed25519 public key. Required (fail-closed).
	TrustedKeys map[string]ed25519.PublicKey
	// HTTPClient optionally overrides the HTTP client used to fetch FeedURL.
	HTTPClient *http.Client
	// Clock overrides wall-clock time for expiry and cache TTL checks.
	Clock ports.Clock
	// CacheTTL bounds how long a verified feed is reused before re-fetching.
	CacheTTL time.Duration
	// MaxFeedBytes overrides the default 2 MiB payload cap.
	MaxFeedBytes int64
	// URLOptions controls validation of endpoint URLs inside verified entries.
	URLOptions URLValidationOptions
	// AllowPrivateFetchForTest permits fetching FeedURL from localhost/httptest in offline tests
	// while still enforcing strict HTTPS/SSRF validation on entries inside the feed via URLOptions.
	AllowPrivateFetchForTest bool
	Logger                   *slog.Logger
	Tracer                   trace.Tracer
}

// CloudDirectoryDetector fetches, cryptographically verifies, caches, and queries
// HuGo's Ed25519-signed Cloud Known Connector Directory. It implements both
// prodcap.IntegrationDetector and OriginTrustOracle.
type CloudDirectoryDetector struct {
	cfg    CloudDirectoryConfig
	client *http.Client
	clock  ports.Clock
	tracer trace.Tracer

	mu          sync.RWMutex
	cached      *DirectoryPayload
	cachedKeyID string
	cachedExp   time.Time
	fetchedAt   time.Time
}

var (
	_ prodcap.IntegrationDetector = (*CloudDirectoryDetector)(nil)
	_ OriginTrustOracle           = (*CloudDirectoryDetector)(nil)
)

// NewCloudDirectoryDetector creates a CloudDirectoryDetector.
func NewCloudDirectoryDetector(cfg CloudDirectoryConfig) (*CloudDirectoryDetector, error) {
	if strings.TrimSpace(cfg.FeedURL) == "" && cfg.FeedSource == nil {
		return nil, fmt.Errorf("%w: FeedURL or FeedSource is required", ports.ErrInvalidInput)
	}
	if len(cfg.TrustedKeys) == 0 {
		return nil, fmt.Errorf("%w: TrustedKeys must contain at least one Ed25519 public key", ports.ErrInvalidInput)
	}
	keysCopy := make(map[string]ed25519.PublicKey, len(cfg.TrustedKeys))
	for kid, pub := range cfg.TrustedKeys {
		k := strings.TrimSpace(kid)
		if k == "" || len(pub) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("%w: invalid trusted key %q", ports.ErrInvalidInput, kid)
		}
		keysCopy[k] = slices.Clone(pub)
	}
	cfg.TrustedKeys = keysCopy
	if cfg.CacheTTL <= 0 {
		cfg.CacheTTL = DefaultDirectoryCacheTTL
	}
	if cfg.MaxFeedBytes <= 0 {
		cfg.MaxFeedBytes = MaxDirectoryFeedBodyBytes
	}

	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	tr := cfg.Tracer
	if tr == nil {
		tr = otel.Tracer(telemetry.InstrumentationName)
	}
	client := cfg.HTTPClient
	if client == nil {
		client = NewSafeHTTPClient(SafeHTTPConfig{
			Timeout:             DefaultProbeTimeout,
			MaxRedirects:        DefaultMaxRedirects,
			IPResolver:          cfg.URLOptions.IPResolver,
			AllowInsecureHTTP:   cfg.AllowPrivateFetchForTest,
			AllowPrivateForTest: cfg.AllowPrivateFetchForTest,
		})
	}
	return &CloudDirectoryDetector{
		cfg:    cfg,
		client: client,
		clock:  clk,
		tracer: tr,
	}, nil
}

// Name returns the detector identifier ("cloud_directory").
func (d *CloudDirectoryDetector) Name() string { return string(prodcap.ProtocolCloudDirectory) }

// Refresh fetches and verifies the signed directory feed immediately, updating
// the in-memory cache ONLY if cryptographic signature, expiry, and schema checks pass.
func (d *CloudDirectoryDetector) Refresh(ctx context.Context) error {
	_, _, err := d.loadFeed(ctx, true)
	return err
}

// Detect returns verified Cloud Known Directory candidates matching domain.
func (d *CloudDirectoryDetector) Detect(ctx context.Context, domain string) ([]prodcap.DiscoveredCandidate, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	normDomain, err := NormalizeDomain(domain)
	if err != nil {
		return nil, err
	}

	var span trace.Span
	if d.tracer != nil {
		ctx, span = d.tracer.Start(ctx, "mcp.discovery.cloud_directory")
		defer span.End()
	}

	payload, keyID, err := d.loadFeed(ctx, false)
	if err != nil {
		if span != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
		}
		return nil, err
	}

	var out []prodcap.DiscoveredCandidate
	for _, entry := range payload.Entries {
		if !DomainMatchesPattern(normDomain, entry.Domain) {
			continue
		}
		meta := map[string]any{
			"directory_key_id": keyID,
			"connector_kind":   string(entry.ConnectorKind),
			"matched_pattern":  entry.Domain,
			"signed_directory": true,
		}
		if entry.DocumentationURL != "" {
			meta["documentation_url"] = entry.DocumentationURL
		}
		for k, v := range entry.Metadata {
			meta[k] = v
		}
		ttl := time.Duration(entry.TTLSeconds) * time.Second
		if ttl <= 0 {
			ttl = d.cfg.CacheTTL
		}
		out = append(out, prodcap.DiscoveredCandidate{
			Domain:         normDomain,
			Protocol:       prodcap.ProtocolCloudDirectory,
			EndpointURL:    entry.EndpointURL,
			VendorName:     entry.VendorName,
			Transport:      entry.Transport,
			AuthMethod:     entry.AuthMethod,
			OriginVerified: true,
			TrustTier:      string(entry.TrustTier),
			Capabilities:   slices.Clone(entry.Capabilities),
			Metadata:       meta,
			TTL:            ttl,
		})
	}

	if span != nil {
		span.SetAttributes(attribute.Int("candidate_count", len(out)))
		span.SetStatus(codes.Ok, "")
	}
	return rankAndDedupeCandidates(out), nil
}

// IsSignedEndpointForDomain reports whether the exact (domain, endpointURL) pair
// is attested in the verified, unexpired Cloud Known Directory feed.
func (d *CloudDirectoryDetector) IsSignedEndpointForDomain(ctx context.Context, domain, endpointURL string) bool {
	if d == nil {
		return false
	}
	cands, err := d.Detect(ctx, domain)
	if err != nil {
		return false
	}
	want := strings.ToLower(strings.TrimRight(strings.TrimSpace(endpointURL), "/"))
	if want == "" {
		return false
	}
	for _, c := range cands {
		got := strings.ToLower(strings.TrimRight(strings.TrimSpace(c.EndpointURL), "/"))
		if got == want && c.OriginVerified {
			return true
		}
	}
	return false
}

func (d *CloudDirectoryDetector) loadFeed(ctx context.Context, forceRefresh bool) (DirectoryPayload, string, error) {
	now := d.clock.Now().UTC()

	if !forceRefresh {
		d.mu.RLock()
		if d.cached != nil && !now.After(d.cachedExp) && now.Sub(d.fetchedAt) < d.cfg.CacheTTL {
			cp := cloneDirectoryPayload(*d.cached)
			kid := d.cachedKeyID
			d.mu.RUnlock()
			return cp, kid, nil
		}
		d.mu.RUnlock()
	}

	raw, err := d.fetchRawFeed(ctx)
	if err != nil {
		return DirectoryPayload{}, "", err
	}

	var feed SignedDirectoryFeed
	if err := json.Unmarshal(raw, &feed); err != nil {
		return DirectoryPayload{}, "", fmt.Errorf("%w: invalid signed feed JSON: %v", ErrInvalidSignature, err)
	}

	payload, err := VerifyDirectoryFeed(ctx, feed, d.cfg.TrustedKeys, now, d.cfg.URLOptions)
	if err != nil {
		if d.cfg.Logger != nil {
			d.cfg.Logger.Warn(LogEvent,
				slog.String("op", "cloud_directory_verify"),
				slog.String("key_id", strings.TrimSpace(feed.KeyID)),
				slog.String("outcome", "rejected"),
				slog.String("error", err.Error()),
			)
		}
		return DirectoryPayload{}, "", err
	}

	d.mu.Lock()
	cp := cloneDirectoryPayload(payload)
	d.cached = &cp
	d.cachedKeyID = strings.TrimSpace(feed.KeyID)
	d.cachedExp = feed.ExpiresAt.UTC()
	d.fetchedAt = now
	d.mu.Unlock()

	return cloneDirectoryPayload(payload), strings.TrimSpace(feed.KeyID), nil
}

func (d *CloudDirectoryDetector) fetchRawFeed(ctx context.Context) ([]byte, error) {
	if d.cfg.FeedSource != nil {
		raw, err := d.cfg.FeedSource(ctx)
		if err != nil {
			return nil, err
		}
		if int64(len(raw)) > d.cfg.MaxFeedBytes {
			return nil, fmt.Errorf("%w: directory feed exceeds %d bytes", ErrBodyTooLarge, d.cfg.MaxFeedBytes)
		}
		return raw, nil
	}

	fetchURLOpts := URLValidationOptions{
		AllowInsecureHTTP:   d.cfg.AllowPrivateFetchForTest,
		AllowPrivateForTest: d.cfg.AllowPrivateFetchForTest,
		IPResolver:          d.cfg.URLOptions.IPResolver,
	}
	u, err := ValidateEndpointURL(ctx, d.cfg.FeedURL, fetchURLOpts)
	if err != nil {
		return nil, fmt.Errorf("cloud directory feed url: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := d.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch cloud directory feed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch cloud directory feed: unexpected HTTP status %d", resp.StatusCode)
	}

	limited := io.LimitReader(resp.Body, d.cfg.MaxFeedBytes+1)
	body, err := io.ReadAll(limited)
	if err != nil {
		return nil, fmt.Errorf("read cloud directory feed: %w", err)
	}
	if int64(len(body)) > d.cfg.MaxFeedBytes {
		return nil, fmt.Errorf("%w: directory feed exceeds %d bytes", ErrBodyTooLarge, d.cfg.MaxFeedBytes)
	}
	return body, nil
}

func cloneDirectoryPayload(p DirectoryPayload) DirectoryPayload {
	out := DirectoryPayload{
		Entries: make([]DirectoryEntry, len(p.Entries)),
	}
	for i, e := range p.Entries {
		cp := e
		if len(e.Capabilities) > 0 {
			cp.Capabilities = slices.Clone(e.Capabilities)
		}
		if len(e.Metadata) > 0 {
			cp.Metadata = maps.Clone(e.Metadata)
		}
		out.Entries[i] = cp
	}
	return out
}

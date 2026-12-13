// Package gsm implements ports.Secrets backed by Google Cloud Secret Manager
// with a thread-safe 5-minute TTL cache and an injectable backend transport.
package gsm

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultCacheTTL is the default in-memory cache lifetime for resolved secrets.
	DefaultCacheTTL = 5 * time.Minute

	// DefaultEndpoint is the Google Cloud Secret Manager v1 REST API base URL.
	DefaultEndpoint = "https://secretmanager.googleapis.com"

	// DefaultMetadataTokenURL is the GCE/GKE metadata server OAuth2 token endpoint.
	DefaultMetadataTokenURL = "http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/token"
)

var (
	_ ports.Secrets = (*Store)(nil)

	crc32cTable = crc32.MakeTable(crc32.Castagnoli)
)

// Backend abstracts Google Cloud Secret Manager version access and writes so
// production uses HTTPBackend against Secret Manager and tests can inject
// deterministic fakes without calling live GCP APIs.
//
// Implementations MUST NEVER include secret values or bearer tokens in errors.
type Backend interface {
	// AccessLatest returns the payload of the latest enabled version of secretID.
	// It must return ports.ErrNotFound when the secret or an enabled version does not exist.
	AccessLatest(ctx context.Context, project, secretID string) (string, error)

	// AddVersion writes payload as a new enabled version of secretID, creating the
	// secret shell if it does not yet exist.
	AddVersion(ctx context.Context, project, secretID, payload string) error
}

// Config configures a Secret Manager-backed ports.Secrets store.
type Config struct {
	// Project is the GCP project ID hosting Secret Manager secrets (required).
	Project string

	// Backend executes Secret Manager operations. Defaults to NewHTTPBackend.
	Backend Backend

	// Clock supplies wall time for TTL cache expiry. Defaults to ports.RealClock{}.
	Clock ports.Clock

	// TTL sets the cache entry lifetime. Zero defaults to DefaultCacheTTL (5m).
	// A negative value disables caching.
	TTL time.Duration

	// SecretIDs optionally maps logical secret keys (for example "SESSION_SIGNING_KEY")
	// to GCP Secret Manager secret IDs (for example "hugo-session-signing-key").
	SecretIDs map[string]string

	// StrictScheme, when true, rejects SecretRefs whose scheme is not ports.SecretSchemeGSM.
	StrictScheme bool
}

type cacheEntry struct {
	value     string
	expiresAt time.Time
}

// Store implements ports.Secrets over Google Cloud Secret Manager with a
// thread-safe TTL cache.
type Store struct {
	project      string
	backend      Backend
	clock        ports.Clock
	ttl          time.Duration
	secretIDs    map[string]string
	strictScheme bool

	mu     sync.RWMutex
	cache  map[string]cacheEntry
	keyGen map[string]uint64
}

// New constructs a Secret Manager Store with the supplied configuration.
func New(cfg Config) (*Store, error) {
	project := strings.TrimSpace(cfg.Project)
	if project == "" {
		return nil, fmt.Errorf("gsm: project is required: %w", ports.ErrInvalidInput)
	}

	backend := cfg.Backend
	if backend == nil {
		backend = NewHTTPBackend(HTTPBackendConfig{})
	}

	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}

	ttl := cfg.TTL
	if ttl == 0 {
		ttl = DefaultCacheTTL
	}

	ids := make(map[string]string, len(cfg.SecretIDs))
	for k, v := range cfg.SecretIDs {
		ids[k] = v
	}

	return &Store{
		project:      project,
		backend:      backend,
		clock:        clk,
		ttl:          ttl,
		secretIDs:    ids,
		strictScheme: cfg.StrictScheme,
		cache:        make(map[string]cacheEntry),
		keyGen:       make(map[string]uint64),
	}, nil
}

// Get resolves ref from the TTL cache or Google Cloud Secret Manager.
// It returns ports.ErrInvalidSecretRef for malformed or unsupported references
// and ports.ErrNotFound when the secret does not exist.
func (s *Store) Get(ctx context.Context, ref string) (string, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return "", err
		}
	}

	parsed, err := ports.ParseSecretRef(ref)
	if err != nil {
		return "", err
	}
	if s.strictScheme && parsed.Scheme != ports.SecretSchemeGSM {
		return "", ports.ErrInvalidSecretRef
	}

	project, secretID, err := s.resolveTarget(parsed)
	if err != nil {
		return "", err
	}
	cacheKey := canonicalCacheKey(project, secretID)
	now := s.clock.Now()

	s.mu.RLock()
	if s.ttl > 0 {
		if entry, ok := s.cache[cacheKey]; ok && now.Before(entry.expiresAt) {
			s.mu.RUnlock()
			return entry.value, nil
		}
	}
	startGen := s.keyGen[cacheKey]
	s.mu.RUnlock()

	val, err := s.backend.AccessLatest(ctx, project, secretID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return "", fmt.Errorf("gsm: secret %q: %w", parsed.Key, ports.ErrNotFound)
		}
		return "", fmt.Errorf("gsm: access secret %q: %w", parsed.Key, err)
	}

	if s.ttl > 0 {
		s.mu.Lock()
		if s.keyGen[cacheKey] == startGen {
			s.cache[cacheKey] = cacheEntry{
				value:     val,
				expiresAt: s.clock.Now().Add(s.ttl),
			}
		}
		s.mu.Unlock()
	}

	return val, nil
}

// Put writes value as a new version in Secret Manager and refreshes the cache
// entry atomically so subsequent reads observe the updated value immediately.
// Returned errors never contain the secret value.
func (s *Store) Put(ctx context.Context, ref string, value string) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}

	parsed, err := ports.ParseSecretRef(ref)
	if err != nil {
		return err
	}
	if s.strictScheme && parsed.Scheme != ports.SecretSchemeGSM {
		return ports.ErrInvalidSecretRef
	}

	project, secretID, err := s.resolveTarget(parsed)
	if err != nil {
		return err
	}
	cacheKey := canonicalCacheKey(project, secretID)

	if err := s.backend.AddVersion(ctx, project, secretID, value); err != nil {
		return fmt.Errorf("gsm: write secret %q: %w", parsed.Key, err)
	}

	s.mu.Lock()
	s.keyGen[cacheKey]++
	if s.ttl > 0 {
		s.cache[cacheKey] = cacheEntry{
			value:     value,
			expiresAt: s.clock.Now().Add(s.ttl),
		}
	} else {
		delete(s.cache, cacheKey)
	}
	s.mu.Unlock()

	return nil
}

// Invalidate removes ref from the local cache, forcing the next Get to read
// from Secret Manager.
func (s *Store) Invalidate(ref string) {
	parsed, err := ports.ParseSecretRef(ref)
	if err != nil {
		return
	}
	if s.strictScheme && parsed.Scheme != ports.SecretSchemeGSM {
		return
	}
	project, secretID, err := s.resolveTarget(parsed)
	if err != nil {
		return
	}
	cacheKey := canonicalCacheKey(project, secretID)
	s.mu.Lock()
	s.keyGen[cacheKey]++
	delete(s.cache, cacheKey)
	s.mu.Unlock()
}

// ClearCache evicts every entry from the local cache.
func (s *Store) ClearCache() {
	s.mu.Lock()
	for k := range s.cache {
		s.keyGen[k]++
		delete(s.cache, k)
	}
	s.mu.Unlock()
}

func canonicalCacheKey(project, secretID string) string {
	return project + "/" + secretID
}

func (s *Store) resolveTarget(parsed ports.SecretRef) (string, string, error) {
	if parsed.Scheme == ports.SecretSchemeGSM {
		trimmed := strings.Trim(parsed.Key, "/")
		if strings.HasPrefix(trimmed, "projects/") || trimmed == "projects" {
			proj, sid, ok := parseGSMResourcePath(parsed.Key)
			if !ok {
				return "", "", fmt.Errorf("gsm: invalid or unsupported resource ref %q (only /versions/latest or unversioned refs are supported): %w", parsed.Key, ports.ErrInvalidSecretRef)
			}
			return proj, sid, nil
		}
		if mapped, ok := s.secretIDs[parsed.Key]; ok && mapped != "" {
			return s.project, mapped, nil
		}
		return s.project, sanitizeSecretID(parsed.Key), nil
	}
	return s.project, string(parsed.Scheme) + "--" + sanitizeSecretID(parsed.Key), nil
}

// parseGSMResourcePath parses canonical GCP Secret Manager resource names:
//   - projects/<project>/secrets/<secret_id>
//   - projects/<project>/secrets/<secret_id>/versions/latest
//
// Pinned non-`latest` versions (e.g. `/versions/1`) are rejected so callers
// never silently read `latest` when requesting a specific version.
func parseGSMResourcePath(key string) (project, secretID string, ok bool) {
	parts := strings.Split(strings.Trim(key, "/"), "/")
	if len(parts) != 4 && len(parts) != 6 {
		return "", "", false
	}
	if parts[0] != "projects" || parts[2] != "secrets" {
		return "", "", false
	}
	proj := strings.TrimSpace(parts[1])
	sid := strings.TrimSpace(parts[3])
	if proj == "" || sid == "" || !isSafeGSMPathSegment(proj) || !isSafeGSMPathSegment(sid) {
		return "", "", false
	}
	if len(parts) == 6 {
		if parts[4] != "versions" {
			return "", "", false
		}
		if strings.TrimSpace(parts[5]) != "latest" {
			return "", "", false
		}
	}
	return proj, sid, true
}

func isSafeGSMPathSegment(seg string) bool {
	for i := 0; i < len(seg); i++ {
		if !isGSMSafeByte(seg[i]) {
			return false
		}
	}
	return len(seg) > 0
}

// sanitizeSecretID encodes keys into valid GCP Secret Manager IDs ([A-Za-z0-9_-]).
// Keys already composed solely of [A-Za-z0-9_-] are returned unchanged.
func sanitizeSecretID(key string) string {
	allSafe := true
	for i := 0; i < len(key); i++ {
		c := key[i]
		if !isGSMSafeByte(c) {
			allSafe = false
			break
		}
	}
	if allSafe {
		return key
	}
	var b strings.Builder
	b.Grow(len(key) + 8)
	for i := 0; i < len(key); i++ {
		c := key[i]
		if isGSMSafeByte(c) {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "-%02x-", c)
		}
	}
	return b.String()
}

func isGSMSafeByte(c byte) bool {
	return (c >= 'a' && c <= 'z') ||
		(c >= 'A' && c <= 'Z') ||
		(c >= '0' && c <= '9') ||
		c == '_' || c == '-'
}

// TokenSource returns an OAuth2 bearer access token for Secret Manager API calls.
type TokenSource func(ctx context.Context) (string, error)

// HTTPBackendConfig configures the REST HTTPBackend for Google Cloud Secret Manager.
type HTTPBackendConfig struct {
	// Endpoint defaults to DefaultEndpoint.
	Endpoint string

	// HTTPClient defaults to a 10-second timeout client.
	HTTPClient *http.Client

	// TokenSource supplies OAuth2 bearer tokens. Defaults to environment token
	// (GOOGLE_OAUTH_ACCESS_TOKEN) or the GCE/GKE metadata server.
	TokenSource TokenSource

	// MetadataTokenURL overrides DefaultMetadataTokenURL for testing.
	MetadataTokenURL string

	// Clock is used for metadata token caching. Defaults to ports.RealClock{}.
	Clock ports.Clock
}

// HTTPBackend implements Backend over the Google Cloud Secret Manager v1 REST API.
type HTTPBackend struct {
	endpoint         string
	client           *http.Client
	tokenSource      TokenSource
	metadataTokenURL string
	clock            ports.Clock

	tokMu     sync.Mutex
	tokVal    string
	tokExpiry time.Time
}

// NewHTTPBackend constructs a REST HTTPBackend for Google Cloud Secret Manager.
func NewHTTPBackend(cfg HTTPBackendConfig) *HTTPBackend {
	endpoint := strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/")
	if endpoint == "" {
		endpoint = DefaultEndpoint
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	metaURL := strings.TrimSpace(cfg.MetadataTokenURL)
	if metaURL == "" {
		metaURL = DefaultMetadataTokenURL
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	return &HTTPBackend{
		endpoint:         endpoint,
		client:           client,
		tokenSource:      cfg.TokenSource,
		metadataTokenURL: metaURL,
		clock:            clk,
	}
}

type accessSecretVersionResponse struct {
	Payload struct {
		Data       string `json:"data"`
		DataCRC32C string `json:"dataCrc32c,omitempty"`
	} `json:"payload"`
}

type addSecretVersionRequest struct {
	Payload struct {
		Data       string `json:"data"`
		DataCRC32C string `json:"dataCrc32c,omitempty"`
	} `json:"payload"`
}

type createSecretRequest struct {
	Replication struct {
		Automatic struct{} `json:"automatic"`
	} `json:"replication"`
}

// AccessLatest fetches the latest enabled version of secretID from Secret Manager.
func (b *HTTPBackend) AccessLatest(ctx context.Context, project, secretID string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	token, err := b.bearerToken(ctx)
	if err != nil {
		return "", err
	}

	u := fmt.Sprintf("%s/v1/projects/%s/secrets/%s/versions/latest:access",
		b.endpoint, url.PathEscape(project), url.PathEscape(secretID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", fmt.Errorf("gsm http: build request: %w", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := b.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("gsm http: access request failed")
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()

	if resp.StatusCode == http.StatusNotFound {
		return "", ports.ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("gsm http: access returned status %d", resp.StatusCode)
	}

	var parsed accessSecretVersionResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&parsed); err != nil {
		return "", fmt.Errorf("gsm http: decode access response failed")
	}

	raw, err := base64.StdEncoding.DecodeString(parsed.Payload.Data)
	if err != nil {
		return "", fmt.Errorf("gsm http: decode payload failed")
	}

	if parsed.Payload.DataCRC32C != "" {
		wantCRC, err := strconv.ParseInt(parsed.Payload.DataCRC32C, 10, 64)
		if err != nil {
			return "", fmt.Errorf("gsm http: invalid payload checksum")
		}
		gotCRC := int64(crc32.Checksum(raw, crc32cTable))
		if gotCRC != wantCRC {
			return "", fmt.Errorf("gsm http: payload checksum mismatch")
		}
	}

	return string(raw), nil
}

// AddVersion appends payload as a new enabled version of secretID, creating the
// secret shell first when Secret Manager returns 404.
func (b *HTTPBackend) AddVersion(ctx context.Context, project, secretID, payload string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	token, err := b.bearerToken(ctx)
	if err != nil {
		return err
	}

	status, err := b.postAddVersion(ctx, token, project, secretID, payload)
	if err != nil {
		return err
	}
	if status == http.StatusOK || status == http.StatusCreated {
		return nil
	}
	if status != http.StatusNotFound {
		return fmt.Errorf("gsm http: addVersion returned status %d", status)
	}

	if err := b.createSecret(ctx, token, project, secretID); err != nil {
		return err
	}

	status, err = b.postAddVersion(ctx, token, project, secretID, payload)
	if err != nil {
		return err
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return fmt.Errorf("gsm http: addVersion after create returned status %d", status)
	}
	return nil
}

func (b *HTTPBackend) postAddVersion(ctx context.Context, token, project, secretID, payload string) (int, error) {
	raw := []byte(payload)
	var body addSecretVersionRequest
	body.Payload.Data = base64.StdEncoding.EncodeToString(raw)
	body.Payload.DataCRC32C = strconv.FormatInt(int64(crc32.Checksum(raw, crc32cTable)), 10)

	encoded, err := json.Marshal(body)
	if err != nil {
		return 0, fmt.Errorf("gsm http: encode addVersion request failed")
	}

	u := fmt.Sprintf("%s/v1/projects/%s/secrets/%s:addVersion",
		b.endpoint, url.PathEscape(project), url.PathEscape(secretID))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(encoded))
	if err != nil {
		return 0, fmt.Errorf("gsm http: build addVersion request failed")
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := b.client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("gsm http: addVersion request failed")
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()
	return resp.StatusCode, nil
}

func (b *HTTPBackend) createSecret(ctx context.Context, token, project, secretID string) error {
	var body createSecretRequest
	encoded, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("gsm http: encode create secret request failed")
	}

	u := fmt.Sprintf("%s/v1/projects/%s/secrets?secretId=%s",
		b.endpoint, url.PathEscape(project), url.QueryEscape(secretID))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(encoded))
	if err != nil {
		return fmt.Errorf("gsm http: build create secret request failed")
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := b.client.Do(req)
	if err != nil {
		return fmt.Errorf("gsm http: create secret request failed")
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()

	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated || resp.StatusCode == http.StatusConflict {
		return nil
	}
	return fmt.Errorf("gsm http: create secret returned status %d", resp.StatusCode)
}

type metadataTokenResponse struct {
	AccessToken string `json:"access_token"`
	ExpiresIn   int64  `json:"expires_in"`
}

func (b *HTTPBackend) bearerToken(ctx context.Context) (string, error) {
	if b.tokenSource != nil {
		tok, err := b.tokenSource(ctx)
		if err != nil {
			return "", fmt.Errorf("gsm http: obtain access token failed")
		}
		return tok, nil
	}
	if tok := strings.TrimSpace(os.Getenv("GOOGLE_OAUTH_ACCESS_TOKEN")); tok != "" {
		return tok, nil
	}

	b.tokMu.Lock()
	if b.tokVal != "" && b.clock.Now().Before(b.tokExpiry) {
		tok := b.tokVal
		b.tokMu.Unlock()
		return tok, nil
	}
	b.tokMu.Unlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.metadataTokenURL, nil)
	if err != nil {
		return "", fmt.Errorf("gsm http: build metadata token request failed")
	}
	req.Header.Set("Metadata-Flavor", "Google")

	resp, err := b.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("gsm http: metadata token request failed")
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("gsm http: metadata token returned status %d", resp.StatusCode)
	}

	var parsed metadataTokenResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&parsed); err != nil {
		return "", fmt.Errorf("gsm http: decode metadata token failed")
	}
	if parsed.AccessToken == "" {
		return "", fmt.Errorf("gsm http: metadata server returned empty access token")
	}

	ttl := time.Duration(parsed.ExpiresIn)*time.Second - time.Minute
	if ttl < 0 {
		ttl = 0
	}

	b.tokMu.Lock()
	b.tokVal = parsed.AccessToken
	b.tokExpiry = b.clock.Now().Add(ttl)
	b.tokMu.Unlock()

	return parsed.AccessToken, nil
}

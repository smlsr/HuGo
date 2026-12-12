// Package gcs implements ports.Blobs over Google Cloud Storage (and
// fake-gcs-server locally via STORAGE_EMULATOR_HOST) using tenant-isolated
// object keys `accounts/<account_id>/blobs/<sha256>` and GCS V4 signed URLs.
package gcs

import (
	"bytes"
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultEndpoint is the Google Cloud Storage API base URL.
	DefaultEndpoint = "https://storage.googleapis.com"

	// DefaultMetadataTokenURL is the GCE/GKE metadata server OAuth2 token endpoint.
	DefaultMetadataTokenURL = "http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/token"

	// DefaultMetadataEmailURL is the GCE/GKE metadata server default service-account email endpoint.
	DefaultMetadataEmailURL = "http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/email"

	// DefaultIAMCredentialsEndpoint is the Google IAM Credentials API base URL.
	DefaultIAMCredentialsEndpoint = "https://iamcredentials.googleapis.com"

	// DefaultDownloadTTL is the default validity window for short-lived signed GET URLs.
	DefaultDownloadTTL = 5 * time.Minute

	// MaxSignedURLTTL is the hard GCS V4 signed URL maximum (7 days).
	MaxSignedURLTTL = 7 * 24 * time.Hour

	// DefaultMaxUploadBytes caps single blob uploads (512 MiB).
	DefaultMaxUploadBytes int64 = 512 << 20

	// DefaultContentType is applied when an upload does not specify a MIME type.
	DefaultContentType = "application/octet-stream"

	// memorySpillThreshold buffers small Put bodies in RAM before spilling to a temp file.
	memorySpillThreshold int64 = 4 << 20

	metadataEmailTimeout = 3 * time.Second
	gcsStorageScope      = "https://www.googleapis.com/auth/devstorage.read_write"
	goog4ScopePath       = "auto/storage/goog4_request"
)

var _ ports.Blobs = (*Store)(nil)

// TokenSource supplies OAuth2 bearer tokens for authenticating requests to GCS.
// Implementations MUST NEVER include token values in error messages.
type TokenSource interface {
	Token(ctx context.Context) (string, error)
}

// URLSigner signs GCS V4 string-to-sign payloads for pre-signed upload and download URLs.
type URLSigner interface {
	AccessID() string
	Algorithm() string
	SignBytes(ctx context.Context, payload []byte) ([]byte, error)
}

// Config configures a GCS-backed ports.Blobs Store.
type Config struct {
	// Bucket is the GCS bucket name storing tenant blobs (required).
	Bucket string

	// Endpoint overrides DefaultEndpoint when EmulatorHost is empty.
	Endpoint string

	// EmulatorHost targets a local fake-gcs-server (for example
	// "http://fake-gcs-server:4443"). When set, OAuth2 auth is omitted and
	// emulator-compatible signed URLs are issued against PublicEndpoint.
	EmulatorHost string

	// PublicEndpoint overrides the scheme+host used in signed URLs returned to
	// external clients. Defaults to EmulatorHost in emulator mode or Endpoint
	// in real GCS mode.
	PublicEndpoint string

	// HTTPClient executes GCS API requests. Defaults to a timeout-bounded client.
	HTTPClient *http.Client

	// TokenSource supplies OAuth2 tokens for real GCS API calls. Ignored in
	// emulator mode.
	TokenSource TokenSource

	// Signer signs GCS V4 signed URLs. When nil, derived from ServiceAccountJSON,
	// PrivateKeyPEM + SigningEmail, IAMSignBlob (when SigningEmail is set), or
	// an HMAC signer in emulator mode.
	Signer URLSigner

	// SigningEmail is the GCP service account email placed in X-Goog-Credential.
	SigningEmail string

	// MetadataEmailURL overrides DefaultMetadataEmailURL for GKE Workload
	// Identity service-account email discovery when SigningEmail is unset.
	MetadataEmailURL string

	// IAMCredentialsEndpoint overrides DefaultIAMCredentialsEndpoint when using
	// IAMSignBlobSigner under Workload Identity.
	IAMCredentialsEndpoint string

	// PrivateKeyPEM is an optional PKCS#1 or PKCS#8 RSA private key PEM for V4 signing.
	// Never logged.
	PrivateKeyPEM []byte

	// ServiceAccountJSON is an optional GCP service account key JSON document.
	// Never logged.
	ServiceAccountJSON []byte

	// EmulatorHMACKey optionally fixes the HMAC key used for emulator signed URLs.
	// Never logged.
	EmulatorHMACKey []byte

	// Clock supplies deterministic UTC timestamps. Defaults to ports.RealClock{}.
	Clock ports.Clock

	// MaxUploadBytes bounds single blob sizes. Defaults to DefaultMaxUploadBytes.
	MaxUploadBytes int64

	// Logger receives structured warning/error logs (never tokens or signed URLs).
	Logger *slog.Logger
}

// Store implements ports.Blobs over Google Cloud Storage and fake-gcs-server.
type Store struct {
	bucket         string
	endpoint       string
	publicEndpoint string
	emulatorMode   bool
	client         *http.Client
	tokenSource    TokenSource
	signer         URLSigner
	clock          ports.Clock
	maxUploadBytes int64
	logger         *slog.Logger
}

type serviceAccountKey struct {
	ClientEmail string `json:"client_email"`
	PrivateKey  string `json:"private_key"`
	TokenURI    string `json:"token_uri"`
}

// New constructs a validated GCS Store.
func New(cfg Config) (*Store, error) {
	bucket := strings.TrimSpace(cfg.Bucket)
	if !isValidBucketName(bucket) {
		return nil, fmt.Errorf("%w: invalid GCS bucket name", ports.ErrInvalidInput)
	}

	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}

	maxUpload := cfg.MaxUploadBytes
	if maxUpload <= 0 {
		maxUpload = DefaultMaxUploadBytes
	}

	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}

	emulatorHost := strings.TrimSpace(cfg.EmulatorHost)
	emulatorMode := emulatorHost != ""

	rawEndpoint := strings.TrimSpace(cfg.Endpoint)
	if emulatorMode {
		rawEndpoint = emulatorHost
	} else if rawEndpoint == "" {
		rawEndpoint = DefaultEndpoint
	}
	endpoint, err := normalizeBaseURL(rawEndpoint)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid GCS endpoint", ports.ErrInvalidInput)
	}

	rawPublic := strings.TrimSpace(cfg.PublicEndpoint)
	if rawPublic == "" {
		if emulatorMode {
			rawPublic = DefaultEmulatorPublicEndpoint(endpoint)
		} else {
			rawPublic = endpoint
		}
	}
	publicEndpoint, err := normalizeBaseURL(rawPublic)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid GCS public endpoint", ports.ErrInvalidInput)
	}

	var sa *serviceAccountKey
	if len(cfg.ServiceAccountJSON) > 0 {
		parsed, parseErr := parseServiceAccountJSON(cfg.ServiceAccountJSON)
		if parseErr != nil {
			return nil, fmt.Errorf("%w: invalid service account JSON", ports.ErrInvalidInput)
		}
		sa = parsed
	}

	signingEmail := strings.TrimSpace(cfg.SigningEmail)
	if signingEmail == "" && sa != nil {
		signingEmail = strings.TrimSpace(sa.ClientEmail)
	}

	privateKeyPEM := cfg.PrivateKeyPEM
	if len(privateKeyPEM) == 0 && sa != nil && strings.TrimSpace(sa.PrivateKey) != "" {
		privateKeyPEM = []byte(sa.PrivateKey)
	}

	tokenSource := cfg.TokenSource
	if !emulatorMode && tokenSource == nil {
		if len(privateKeyPEM) > 0 && signingEmail != "" {
			key, keyErr := parseRSAPrivateKey(privateKeyPEM)
			if keyErr != nil {
				return nil, fmt.Errorf("%w: invalid RSA private key", ports.ErrInvalidInput)
			}
			tokenURI := ""
			if sa != nil {
				tokenURI = strings.TrimSpace(sa.TokenURI)
			}
			tokenSource = NewServiceAccountTokenSource(signingEmail, key, tokenURI, client, clk)
		} else {
			tokenSource = NewMetadataTokenSource(DefaultMetadataTokenURL, client, clk)
		}
	}

	metadataEmailURL := strings.TrimSpace(cfg.MetadataEmailURL)
	if metadataEmailURL == "" {
		metadataEmailURL = DefaultMetadataEmailURL
	}
	iamEndpoint := strings.TrimSpace(cfg.IAMCredentialsEndpoint)
	if iamEndpoint == "" {
		iamEndpoint = DefaultIAMCredentialsEndpoint
	}

	signer := cfg.Signer
	if signer == nil {
		switch {
		case len(privateKeyPEM) > 0 && signingEmail != "":
			key, keyErr := parseRSAPrivateKey(privateKeyPEM)
			if keyErr != nil {
				return nil, fmt.Errorf("%w: invalid RSA private key", ports.ErrInvalidInput)
			}
			signer = NewRSASigner(signingEmail, key)
		case !emulatorMode && signingEmail != "" && tokenSource != nil:
			signer = NewIAMSignBlobSigner(signingEmail, iamEndpoint, tokenSource, client)
		case !emulatorMode && tokenSource != nil:
			// Resolve the Workload Identity service-account email lazily on first
			// signing call (with retry on transient metadata errors) so brief GKE
			// metadata warmup hiccups never prevent hugo-cloud-api from mounting
			// blob routes at startup.
			signer = newLazyWorkloadIdentitySigner(metadataEmailURL, iamEndpoint, tokenSource, client)
		case emulatorMode:
			hmacKey := cfg.EmulatorHMACKey
			if len(hmacKey) == 0 {
				hmacKey = make([]byte, 32)
				if _, randErr := rand.Read(hmacKey); randErr != nil {
					return nil, fmt.Errorf("gcs: generate emulator signing key: %w", randErr)
				}
			}
			accessID := signingEmail
			if accessID == "" {
				accessID = "emulator@hugo.local"
			}
			signer = NewEmulatorHMACSigner(accessID, hmacKey)
		default:
			return nil, fmt.Errorf("%w: GCS URL signer could not be initialized", ports.ErrUpstreamUnavailable)
		}
	}

	return &Store{
		bucket:         bucket,
		endpoint:       endpoint,
		publicEndpoint: publicEndpoint,
		emulatorMode:   emulatorMode,
		client:         client,
		tokenSource:    tokenSource,
		signer:         signer,
		clock:          clk,
		maxUploadBytes: maxUpload,
		logger:         logger,
	}, nil
}

// Bucket returns the configured GCS bucket name.
func (s *Store) Bucket() string { return s.bucket }

// EmulatorMode reports whether the store is targeting a local fake-gcs-server.
func (s *Store) EmulatorMode() bool { return s.emulatorMode }

// Put streams body while hashing its SHA-256 digest and stores it at
// `accounts/<account_id>/blobs/<sha256>` if not already present (dedupe).
func (s *Store) Put(ctx context.Context, body io.Reader, contentType string) (ports.BlobInfo, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ports.BlobInfo{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.BlobInfo{}, err
	}
	if err := validateAccountID(acct); err != nil {
		return ports.BlobInfo{}, err
	}
	if body == nil {
		return ports.BlobInfo{}, fmt.Errorf("%w: blob body must not be nil", ports.ErrInvalidInput)
	}

	ct := normalizeContentType(contentType)
	staged, err := stageBodyForUpload(body, s.maxUploadBytes)
	if err != nil {
		return ports.BlobInfo{}, err
	}
	defer staged.Close()

	key := ports.BlobObjectKey(acct, staged.sha256)

	// Dedupe: if the exact content-addressed object already exists for this
	// tenant, return its existing metadata without re-uploading.
	if existing, statErr := s.statObject(ctx, key, staged.sha256); statErr == nil {
		if existing.Size == 0 && staged.size > 0 {
			existing.Size = staged.size
		}
		if existing.ContentType == "" {
			existing.ContentType = ct
		}
		return existing, nil
	} else if !errors.Is(statErr, ports.ErrNotFound) {
		return ports.BlobInfo{}, statErr
	}

	uploadURL := fmt.Sprintf(
		"%s/upload/storage/v1/b/%s/o?uploadType=media&name=%s&ifGenerationMatch=0",
		s.endpoint,
		url.PathEscape(s.bucket),
		url.QueryEscape(key),
	)

	reader, err := staged.Reader()
	if err != nil {
		return ports.BlobInfo{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, uploadURL, reader)
	if err != nil {
		return ports.BlobInfo{}, fmt.Errorf("gcs: build upload request: %w", err)
	}
	req.ContentLength = staged.size
	req.Header.Set("Content-Type", ct)
	if err := s.attachAuth(ctx, req); err != nil {
		return ports.BlobInfo{}, err
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return ports.BlobInfo{}, fmt.Errorf("%w: gcs upload transport failure", ports.ErrUpstreamUnavailable)
	}
	defer resp.Body.Close()

	// Concurrent writer created the same content-addressed blob first: treat
	// 412 Precondition Failed as an idempotent dedupe hit without overwriting.
	if resp.StatusCode == http.StatusPreconditionFailed {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		if existing, statErr := s.statObject(ctx, key, staged.sha256); statErr == nil {
			if existing.Size == 0 && staged.size > 0 {
				existing.Size = staged.size
			}
			if existing.ContentType == "" {
				existing.ContentType = ct
			}
			return existing, nil
		}
		return ports.BlobInfo{
			SHA256:      staged.sha256,
			Size:        staged.size,
			ContentType: ct,
			CreatedAt:   s.clock.Now().UTC(),
		}, nil
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return ports.BlobInfo{}, mapGCSHTTPStatus("upload", resp.StatusCode)
	}

	createdAt := s.clock.Now().UTC()
	var meta gcsObjectMetadata
	if decErr := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&meta); decErr == nil {
		if parsed, ok := parseGCSTime(meta.TimeCreated); ok {
			createdAt = parsed
		}
		if strings.TrimSpace(meta.ContentType) != "" {
			ct = strings.TrimSpace(meta.ContentType)
		}
	}

	return ports.BlobInfo{
		SHA256:      staged.sha256,
		Size:        staged.size,
		ContentType: ct,
		CreatedAt:   createdAt,
	}, nil
}

// Get retrieves the tenant-scoped object at `accounts/<account_id>/blobs/<sha256>`.
// Returns (nil, BlobInfo{}, ports.ErrNotFound) when missing or invalid digest.
func (s *Store) Get(ctx context.Context, digest string) (io.ReadCloser, ports.BlobInfo, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, ports.BlobInfo{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, ports.BlobInfo{}, err
	}
	if err := validateAccountID(acct); err != nil {
		return nil, ports.BlobInfo{}, err
	}
	if !ports.IsValidSHA256(digest) {
		return nil, ports.BlobInfo{}, ports.ErrNotFound
	}

	return s.getObject(ctx, ports.BlobObjectKey(acct, digest), digest)
}

func (s *Store) getObject(ctx context.Context, key, digest string) (io.ReadCloser, ports.BlobInfo, error) {
	mediaURL := fmt.Sprintf(
		"%s/storage/v1/b/%s/o/%s?alt=media",
		s.endpoint,
		url.PathEscape(s.bucket),
		url.PathEscape(key),
	)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, mediaURL, nil)
	if err != nil {
		return nil, ports.BlobInfo{}, fmt.Errorf("gcs: build download request: %w", err)
	}
	if err := s.attachAuth(ctx, req); err != nil {
		return nil, ports.BlobInfo{}, err
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, ports.BlobInfo{}, fmt.Errorf("%w: gcs download transport failure", ports.ErrUpstreamUnavailable)
	}
	if resp.StatusCode == http.StatusNotFound {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		return nil, ports.BlobInfo{}, ports.ErrNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		return nil, ports.BlobInfo{}, mapGCSHTTPStatus("get", resp.StatusCode)
	}

	info := ports.BlobInfo{
		SHA256:      digest,
		Size:        resp.ContentLength,
		ContentType: normalizeContentType(resp.Header.Get("Content-Type")),
		CreatedAt:   s.clock.Now().UTC(),
	}
	if lm := strings.TrimSpace(resp.Header.Get("Last-Modified")); lm != "" {
		if t, parseErr := http.ParseTime(lm); parseErr == nil {
			info.CreatedAt = t.UTC()
		}
	}
	if info.Size < 0 {
		if meta, statErr := s.statObject(ctx, key, digest); statErr == nil {
			info.Size = meta.Size
			if !meta.CreatedAt.IsZero() {
				info.CreatedAt = meta.CreatedAt
			}
			if meta.ContentType != "" {
				info.ContentType = meta.ContentType
			}
		} else {
			info.Size = 0
		}
	}

	return resp.Body, info, nil
}

// Exists reports whether `accounts/<account_id>/blobs/<sha256>` exists in GCS.
func (s *Store) Exists(ctx context.Context, digest string) (bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return false, err
	}
	if err := validateAccountID(acct); err != nil {
		return false, err
	}
	if !ports.IsValidSHA256(digest) {
		return false, nil
	}

	key := ports.BlobObjectKey(acct, digest)
	_, err = s.statObject(ctx, key, digest)
	if errors.Is(err, ports.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// Stat returns metadata for `accounts/<account_id>/blobs/<sha256>` without
// downloading its payload.
func (s *Store) Stat(ctx context.Context, digest string) (ports.BlobInfo, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ports.BlobInfo{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.BlobInfo{}, err
	}
	if err := validateAccountID(acct); err != nil {
		return ports.BlobInfo{}, err
	}
	if !ports.IsValidSHA256(digest) {
		return ports.BlobInfo{}, ports.ErrNotFound
	}
	return s.statObject(ctx, ports.BlobObjectKey(acct, digest), digest)
}

// Delete removes `accounts/<account_id>/blobs/<sha256>` from GCS.
func (s *Store) Delete(ctx context.Context, digest string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if err := validateAccountID(acct); err != nil {
		return err
	}
	if !ports.IsValidSHA256(digest) {
		return ports.ErrNotFound
	}

	return s.deleteObject(ctx, ports.BlobObjectKey(acct, digest))
}

func (s *Store) deleteObject(ctx context.Context, key string) error {
	delURL := fmt.Sprintf(
		"%s/storage/v1/b/%s/o/%s",
		s.endpoint,
		url.PathEscape(s.bucket),
		url.PathEscape(key),
	)
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, delURL, nil)
	if err != nil {
		return fmt.Errorf("gcs: build delete request: %w", err)
	}
	if err := s.attachAuth(ctx, req); err != nil {
		return err
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: gcs delete transport failure", ports.ErrUpstreamUnavailable)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

	if resp.StatusCode == http.StatusNotFound {
		return ports.ErrNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return mapGCSHTTPStatus("delete", resp.StatusCode)
	}
	return nil
}

// StagingObjectKey returns the tenant-isolated per-upload staging object key
// `accounts/<account_id>/staging/<sha256>/<upload_id>`.
func StagingObjectKey(accountID, digest, uploadID string) string {
	return fmt.Sprintf("accounts/%s/staging/%s/%s", accountID, digest, uploadID)
}

// StagingObjectPrefix returns the listing prefix for staged uploads of digest
// under accountID: `accounts/<account_id>/staging/<sha256>/`.
func StagingObjectPrefix(accountID, digest string) string {
	return fmt.Sprintf("accounts/%s/staging/%s/", accountID, digest)
}

// SignStagedUploadURL issues a short-lived V4 signed PUT URL targeting an
// isolated per-upload staging key `accounts/<account_id>/staging/<sha256>/<upload_id>`
// with write-once (`X-Goog-If-Generation-Match: 0`) and upload byte-length
// enforcement (`X-Goog-Content-Length-Range`) signed into the URL.
func (s *Store) SignStagedUploadURL(ctx context.Context, uploadID string, req ports.SignedUploadRequest) (ports.SignedURL, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ports.SignedURL{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.SignedURL{}, err
	}
	if err := validateAccountID(acct); err != nil {
		return ports.SignedURL{}, err
	}
	if err := validateUploadID(uploadID); err != nil {
		return ports.SignedURL{}, err
	}
	if !ports.IsValidSHA256(req.SHA256) {
		return ports.SignedURL{}, fmt.Errorf("%w: invalid sha256 digest", ports.ErrInvalidInput)
	}
	if req.Size < 0 || req.Size > s.maxUploadBytes {
		return ports.SignedURL{}, fmt.Errorf("%w: blob size out of range", ports.ErrInvalidInput)
	}

	return s.signUploadForKey(ctx, StagingObjectKey(acct, req.SHA256, uploadID), req)
}

// GetStaged retrieves an unpromoted staged upload at
// `accounts/<account_id>/staging/<sha256>/<upload_id>`.
func (s *Store) GetStaged(ctx context.Context, uploadID, digest string) (io.ReadCloser, ports.BlobInfo, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, ports.BlobInfo{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, ports.BlobInfo{}, err
	}
	if err := validateAccountID(acct); err != nil {
		return nil, ports.BlobInfo{}, err
	}
	if err := validateUploadID(uploadID); err != nil {
		return nil, ports.BlobInfo{}, ports.ErrNotFound
	}
	if !ports.IsValidSHA256(digest) {
		return nil, ports.BlobInfo{}, ports.ErrNotFound
	}

	return s.getObject(ctx, StagingObjectKey(acct, digest, uploadID), digest)
}

// DeleteStaged removes ONLY the isolated staging object
// `accounts/<account_id>/staging/<sha256>/<upload_id>` without touching the
// canonical `accounts/<account_id>/blobs/<sha256>` object.
func (s *Store) DeleteStaged(ctx context.Context, uploadID, digest string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if err := validateAccountID(acct); err != nil {
		return err
	}
	if err := validateUploadID(uploadID); err != nil {
		return ports.ErrNotFound
	}
	if !ports.IsValidSHA256(digest) {
		return ports.ErrNotFound
	}

	return s.deleteObject(ctx, StagingObjectKey(acct, digest, uploadID))
}

// ListStagedUploadIDs lists active staged upload IDs under
// `accounts/<account_id>/staging/<sha256>/` so multi-replica finalize calls
// can locate verified staged objects even if initiate hit a different pod.
func (s *Store) ListStagedUploadIDs(ctx context.Context, digest string) ([]string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	if err := validateAccountID(acct); err != nil {
		return nil, err
	}
	if !ports.IsValidSHA256(digest) {
		return nil, nil
	}

	prefix := StagingObjectPrefix(acct, digest)
	listURL := fmt.Sprintf(
		"%s/storage/v1/b/%s/o?prefix=%s",
		s.endpoint,
		url.PathEscape(s.bucket),
		url.QueryEscape(prefix),
	)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, listURL, nil)
	if err != nil {
		return nil, fmt.Errorf("gcs: build list staged request: %w", err)
	}
	if err := s.attachAuth(ctx, req); err != nil {
		return nil, err
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: gcs list staged transport failure", ports.ErrUpstreamUnavailable)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, mapGCSHTTPStatus("list_staged", resp.StatusCode)
	}

	var out struct {
		Items []gcsObjectMetadata `json:"items"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("%w: invalid gcs list staged response", ports.ErrUpstreamUnavailable)
	}

	ids := make([]string, 0, len(out.Items))
	for _, item := range out.Items {
		if !strings.HasPrefix(item.Name, prefix) {
			continue
		}
		uid := strings.TrimPrefix(item.Name, prefix)
		if validateUploadID(uid) == nil {
			ids = append(ids, uid)
		}
	}
	return ids, nil
}

// PromoteStaged atomically promotes a digest-verified staging object
// `accounts/<account_id>/staging/<sha256>/<upload_id>` to canonical
// `accounts/<account_id>/blobs/<sha256>` with `ifGenerationMatch=0`.
// If the canonical object already exists (412 Precondition Failed or fast-path
// stat hit), PromoteStaged never overwrites it and returns its metadata.
func (s *Store) PromoteStaged(ctx context.Context, uploadID, digest, contentType string) (ports.BlobInfo, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ports.BlobInfo{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.BlobInfo{}, err
	}
	if err := validateAccountID(acct); err != nil {
		return ports.BlobInfo{}, err
	}
	if err := validateUploadID(uploadID); err != nil {
		return ports.BlobInfo{}, fmt.Errorf("%w: invalid upload_id", ports.ErrInvalidInput)
	}
	if !ports.IsValidSHA256(digest) {
		return ports.BlobInfo{}, fmt.Errorf("%w: invalid sha256 digest", ports.ErrInvalidInput)
	}

	srcKey := StagingObjectKey(acct, digest, uploadID)
	dstKey := ports.BlobObjectKey(acct, digest)
	ct := normalizeContentType(contentType)

	// Fast path: never overwrite an already-promoted canonical content-addressed blob.
	if existing, statErr := s.statObject(ctx, dstKey, digest); statErr == nil {
		return existing, nil
	} else if !errors.Is(statErr, ports.ErrNotFound) {
		return ports.BlobInfo{}, statErr
	}

	copyURL := fmt.Sprintf(
		"%s/storage/v1/b/%s/o/%s/copyTo/b/%s/o/%s?ifGenerationMatch=0",
		s.endpoint,
		url.PathEscape(s.bucket),
		url.PathEscape(srcKey),
		url.PathEscape(s.bucket),
		url.PathEscape(dstKey),
	)
	metaBody, _ := json.Marshal(map[string]string{"contentType": ct})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, copyURL, bytes.NewReader(metaBody))
	if err != nil {
		return ports.BlobInfo{}, fmt.Errorf("gcs: build promote copy request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if err := s.attachAuth(ctx, req); err != nil {
		return ports.BlobInfo{}, err
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return ports.BlobInfo{}, fmt.Errorf("%w: gcs promote copy transport failure", ports.ErrUpstreamUnavailable)
	}
	defer resp.Body.Close()

	// Concurrent finalize already promoted canonical object: treat 412 as idempotent hit.
	if resp.StatusCode == http.StatusPreconditionFailed {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return s.statObject(ctx, dstKey, digest)
	}
	if resp.StatusCode == http.StatusNotFound {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return ports.BlobInfo{}, ports.ErrNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return ports.BlobInfo{}, mapGCSHTTPStatus("promote", resp.StatusCode)
	}

	var meta gcsObjectMetadata
	if decErr := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&meta); decErr != nil {
		return s.statObject(ctx, dstKey, digest)
	}
	var size int64
	if strings.TrimSpace(meta.Size) != "" {
		if parsed, parseErr := strconv.ParseInt(strings.TrimSpace(meta.Size), 10, 64); parseErr == nil && parsed >= 0 {
			size = parsed
		}
	}
	createdAt := s.clock.Now().UTC()
	if parsed, ok := parseGCSTime(meta.TimeCreated); ok {
		createdAt = parsed
	}
	resCT := normalizeContentType(meta.ContentType)
	if resCT == DefaultContentType && ct != DefaultContentType {
		resCT = ct
	}
	return ports.BlobInfo{
		SHA256:      digest,
		Size:        size,
		ContentType: resCT,
		CreatedAt:   createdAt,
	}, nil
}

// SignedUploadURL checks whether the tenant already holds req.SHA256 in GCS;
// if so, it returns SignedURL{Exists: true} with an empty URL. Otherwise it
// returns a short-lived V4 signed PUT URL targeting
// `accounts/<account_id>/blobs/<sha256>` with write-once and size enforcement.
func (s *Store) SignedUploadURL(ctx context.Context, req ports.SignedUploadRequest) (ports.SignedURL, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ports.SignedURL{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.SignedURL{}, err
	}
	if err := validateAccountID(acct); err != nil {
		return ports.SignedURL{}, err
	}
	if !ports.IsValidSHA256(req.SHA256) {
		return ports.SignedURL{}, fmt.Errorf("%w: invalid sha256 digest", ports.ErrInvalidInput)
	}
	if req.Size < 0 || req.Size > s.maxUploadBytes {
		return ports.SignedURL{}, fmt.Errorf("%w: blob size out of range", ports.ErrInvalidInput)
	}

	exists, err := s.Exists(ctx, req.SHA256)
	if err != nil {
		return ports.SignedURL{}, err
	}
	if exists {
		return ports.SignedURL{Exists: true}, nil
	}

	signed, err := s.SignUploadURL(ctx, req)
	if errors.Is(err, ports.ErrConflict) {
		return ports.SignedURL{Exists: true}, nil
	}
	return signed, err
}

// SignUploadURL issues a short-lived V4 signed PUT URL for
// `accounts/<account_id>/blobs/<sha256>` with write-once
// (`X-Goog-If-Generation-Match: 0`) and upload byte-length enforcement
// (`X-Goog-Content-Length-Range`) signed into the URL.
func (s *Store) SignUploadURL(ctx context.Context, req ports.SignedUploadRequest) (ports.SignedURL, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ports.SignedURL{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.SignedURL{}, err
	}
	if err := validateAccountID(acct); err != nil {
		return ports.SignedURL{}, err
	}
	if !ports.IsValidSHA256(req.SHA256) {
		return ports.SignedURL{}, fmt.Errorf("%w: invalid sha256 digest", ports.ErrInvalidInput)
	}
	if req.Size < 0 || req.Size > s.maxUploadBytes {
		return ports.SignedURL{}, fmt.Errorf("%w: blob size out of range", ports.ErrInvalidInput)
	}

	return s.signUploadForKey(ctx, ports.BlobObjectKey(acct, req.SHA256), req)
}

func (s *Store) signUploadForKey(ctx context.Context, objectKey string, req ports.SignedUploadRequest) (ports.SignedURL, error) {
	ttl := req.TTL
	if ttl <= 0 {
		ttl = ports.DefaultSignedURLTTL
	}
	if ttl > MaxSignedURLTTL {
		ttl = MaxSignedURLTTL
	}

	ct := normalizeContentType(req.ContentType)
	signedHeaders := map[string]string{
		"Content-Type":                ct,
		"X-Goog-Content-Length-Range": contentLengthRangeHeader(req.Size, s.maxUploadBytes),
		"X-Goog-If-Generation-Match":  "0",
	}

	var (
		signedURL string
		expiresAt time.Time
		err       error
	)
	if s.emulatorMode {
		// Compose fake-gcs-server runs with `-public-host fake-gcs-server:4443`,
		// so XML path-style `PUT /{bucket}/{object}` 404s when host clients connect
		// to `127.0.0.1:4443`. Initiating a JSON resumable upload session yields a
		// host-independent `PUT /upload/storage/v1/b/{bucket}/o?uploadType=resumable&upload_id=...`
		// route that works on any Host header (`127.0.0.1:4443`, `localhost:4443`,
		// `fake-gcs-server:4443`, or a custom STORAGE_PUBLIC_URL).
		resPath, resQuery, initErr := s.initEmulatorResumableUpload(ctx, objectKey, ct, req.Size)
		if initErr != nil {
			return ports.SignedURL{}, initErr
		}
		signedURL, expiresAt, err = s.signV4URLWithPathAndQuery(ctx, http.MethodPut, resPath, resQuery, signedHeaders, ttl)
	} else {
		signedURL, expiresAt, err = s.signV4URL(ctx, http.MethodPut, objectKey, signedHeaders, ttl)
	}
	if err != nil {
		return ports.SignedURL{}, err
	}

	return ports.SignedURL{
		Exists:    false,
		URL:       signedURL,
		Method:    http.MethodPut,
		Headers:   signedHeaders,
		ExpiresAt: expiresAt,
	}, nil
}

func (s *Store) initEmulatorResumableUpload(ctx context.Context, objectKey, contentType string, size int64) (string, [][2]string, error) {
	initURL := fmt.Sprintf(
		"%s/upload/storage/v1/b/%s/o?uploadType=resumable&name=%s&ifGenerationMatch=0",
		s.endpoint,
		url.PathEscape(s.bucket),
		url.QueryEscape(objectKey),
	)
	metaBody, _ := json.Marshal(map[string]string{
		"name":        objectKey,
		"contentType": contentType,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, initURL, bytes.NewReader(metaBody))
	if err != nil {
		return "", nil, fmt.Errorf("gcs: build emulator resumable upload request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Upload-Content-Type", contentType)
	if size > 0 {
		req.Header.Set("X-Upload-Content-Length", strconv.FormatInt(size, 10))
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return "", nil, fmt.Errorf("%w: gcs emulator resumable init transport failure", ports.ErrUpstreamUnavailable)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", nil, mapGCSHTTPStatus("resumable_init", resp.StatusCode)
	}

	rawLoc := strings.TrimSpace(resp.Header.Get("Location"))
	if rawLoc == "" {
		return "", nil, fmt.Errorf("%w: gcs emulator resumable init missing Location header", ports.ErrUpstreamUnavailable)
	}
	locURL, err := url.Parse(rawLoc)
	if err != nil || locURL.Path == "" {
		return "", nil, fmt.Errorf("%w: gcs emulator resumable init returned malformed Location", ports.ErrUpstreamUnavailable)
	}

	resPath := locURL.EscapedPath()
	if resPath == "" {
		resPath = fmt.Sprintf("/upload/storage/v1/b/%s/o", rfc3986Escape(s.bucket))
	}

	qMap := locURL.Query()
	extraQuery := make([][2]string, 0, len(qMap))
	for k, vals := range qMap {
		if strings.HasPrefix(k, "X-Goog-") {
			continue
		}
		for _, v := range vals {
			extraQuery = append(extraQuery, [2]string{k, v})
		}
	}
	return resPath, extraQuery, nil
}

func contentLengthRangeHeader(declaredSize, maxUploadBytes int64) string {
	if declaredSize > 0 {
		return fmt.Sprintf("%d,%d", declaredSize, declaredSize)
	}
	return fmt.Sprintf("0,%d", maxUploadBytes)
}

// SignedDownloadURL issues a short-lived V4 signed GET URL for
// `accounts/<account_id>/blobs/<sha256>`.
func (s *Store) SignedDownloadURL(ctx context.Context, digest string, ttl time.Duration) (ports.SignedURL, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ports.SignedURL{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.SignedURL{}, err
	}
	if err := validateAccountID(acct); err != nil {
		return ports.SignedURL{}, err
	}
	if !ports.IsValidSHA256(digest) {
		return ports.SignedURL{}, fmt.Errorf("%w: invalid sha256 digest", ports.ErrInvalidInput)
	}

	if ttl <= 0 {
		ttl = DefaultDownloadTTL
	}
	if ttl > MaxSignedURLTTL {
		ttl = MaxSignedURLTTL
	}

	key := ports.BlobObjectKey(acct, digest)
	var (
		signedURL string
		expiresAt time.Time
	)
	if s.emulatorMode {
		// Use the host-independent JSON media download route on fake-gcs-server
		// so signed GET / 302 redirects succeed on `127.0.0.1:4443` even when
		// Compose starts fake-gcs-server with `-public-host fake-gcs-server:4443`.
		mediaPath := fmt.Sprintf("/storage/v1/b/%s/o/%s", rfc3986Escape(s.bucket), rfc3986Escape(key))
		signedURL, expiresAt, err = s.signV4URLWithPathAndQuery(ctx, http.MethodGet, mediaPath, [][2]string{{"alt", "media"}}, nil, ttl)
	} else {
		signedURL, expiresAt, err = s.signV4URL(ctx, http.MethodGet, key, nil, ttl)
	}
	if err != nil {
		return ports.SignedURL{}, err
	}

	return ports.SignedURL{
		Exists:    true,
		URL:       signedURL,
		Method:    http.MethodGet,
		ExpiresAt: expiresAt,
	}, nil
}

func (s *Store) signV4URL(
	ctx context.Context,
	method string,
	objectKey string,
	extraHeaders map[string]string,
	ttl time.Duration,
) (string, time.Time, error) {
	return s.signV4URLWithPathAndQuery(ctx, method, encodeGCSPath(s.bucket, objectKey), nil, extraHeaders, ttl)
}

func (s *Store) signV4URLWithPathAndQuery(
	ctx context.Context,
	method string,
	resourcePath string,
	extraQuery [][2]string,
	extraHeaders map[string]string,
	ttl time.Duration,
) (string, time.Time, error) {
	signer := s.signer
	if signer == nil {
		return "", time.Time{}, fmt.Errorf("%w: GCS URL signer not configured", ports.ErrUpstreamUnavailable)
	}
	if resolvable, ok := signer.(resolvableSigner); ok {
		resolved, resolveErr := resolvable.Resolve(ctx)
		if resolveErr != nil {
			return "", time.Time{}, resolveErr
		}
		signer = resolved
	}

	baseURL, err := url.Parse(s.publicEndpoint)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("gcs: parse public endpoint: %w", err)
	}

	now := s.clock.Now().UTC()
	expSecs := int64(ttl / time.Second)
	if expSecs < 1 {
		expSecs = 1
	}
	maxSecs := int64(MaxSignedURLTTL / time.Second)
	if expSecs > maxSecs {
		expSecs = maxSecs
	}
	expiresAt := now.Add(time.Duration(expSecs) * time.Second)

	datestamp := now.Format("20060102")
	timestamp := now.Format("20060102T150405Z")
	credentialScope := datestamp + "/" + goog4ScopePath
	credential := signer.AccessID() + "/" + credentialScope

	if basePath := strings.TrimRight(baseURL.Path, "/"); basePath != "" && !strings.HasPrefix(resourcePath, basePath+"/") {
		resourcePath = basePath + resourcePath
	}

	// Collect lowercase sorted canonical headers (always including host).
	hdrMap := map[string]string{
		"host": baseURL.Host,
	}
	for k, v := range extraHeaders {
		lk := strings.ToLower(strings.TrimSpace(k))
		if lk == "" {
			continue
		}
		hdrMap[lk] = collapseHeaderSpaces(v)
	}
	hdrNames := make([]string, 0, len(hdrMap))
	for k := range hdrMap {
		hdrNames = append(hdrNames, k)
	}
	sort.Strings(hdrNames)

	var canonHeaders strings.Builder
	for _, k := range hdrNames {
		canonHeaders.WriteString(k)
		canonHeaders.WriteByte(':')
		canonHeaders.WriteString(hdrMap[k])
		canonHeaders.WriteByte('\n')
	}
	signedHeaders := strings.Join(hdrNames, ";")

	algo := signer.Algorithm()
	queryParams := make([][2]string, 0, len(extraQuery)+5)
	queryParams = append(queryParams, extraQuery...)
	queryParams = append(queryParams,
		[2]string{"X-Goog-Algorithm", algo},
		[2]string{"X-Goog-Credential", credential},
		[2]string{"X-Goog-Date", timestamp},
		[2]string{"X-Goog-Expires", strconv.FormatInt(expSecs, 10)},
		[2]string{"X-Goog-SignedHeaders", signedHeaders},
	)
	sort.Slice(queryParams, func(i, j int) bool {
		if queryParams[i][0] != queryParams[j][0] {
			return queryParams[i][0] < queryParams[j][0]
		}
		return queryParams[i][1] < queryParams[j][1]
	})

	canonQuery := encodeCanonicalQuery(queryParams)
	canonicalRequest := strings.Join([]string{
		strings.ToUpper(method),
		resourcePath,
		canonQuery,
		canonHeaders.String(),
		signedHeaders,
		"UNSIGNED-PAYLOAD",
	}, "\n")

	reqDigest := sha256.Sum256([]byte(canonicalRequest))
	stringToSign := strings.Join([]string{
		algo,
		timestamp,
		credentialScope,
		hex.EncodeToString(reqDigest[:]),
	}, "\n")

	sigBytes, err := signer.SignBytes(ctx, []byte(stringToSign))
	if err != nil {
		return "", time.Time{}, fmt.Errorf("%w: gcs sign url failed", ports.ErrUpstreamUnavailable)
	}
	sigHex := hex.EncodeToString(sigBytes)

	finalURL := fmt.Sprintf(
		"%s://%s%s?%s&X-Goog-Signature=%s",
		baseURL.Scheme,
		baseURL.Host,
		resourcePath,
		canonQuery,
		sigHex,
	)
	return finalURL, expiresAt, nil
}

type gcsObjectMetadata struct {
	Name        string `json:"name"`
	Bucket      string `json:"bucket"`
	ContentType string `json:"contentType"`
	Size        string `json:"size"`
	TimeCreated string `json:"timeCreated"`
}

func (s *Store) statObject(ctx context.Context, objectKey, digest string) (ports.BlobInfo, error) {
	metaURL := fmt.Sprintf(
		"%s/storage/v1/b/%s/o/%s",
		s.endpoint,
		url.PathEscape(s.bucket),
		url.PathEscape(objectKey),
	)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, metaURL, nil)
	if err != nil {
		return ports.BlobInfo{}, fmt.Errorf("gcs: build stat request: %w", err)
	}
	if err := s.attachAuth(ctx, req); err != nil {
		return ports.BlobInfo{}, err
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return ports.BlobInfo{}, fmt.Errorf("%w: gcs stat transport failure", ports.ErrUpstreamUnavailable)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return ports.BlobInfo{}, ports.ErrNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return ports.BlobInfo{}, mapGCSHTTPStatus("stat", resp.StatusCode)
	}

	var meta gcsObjectMetadata
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&meta); err != nil {
		return ports.BlobInfo{}, fmt.Errorf("%w: invalid gcs metadata response", ports.ErrUpstreamUnavailable)
	}

	var size int64
	if strings.TrimSpace(meta.Size) != "" {
		if parsed, parseErr := strconv.ParseInt(strings.TrimSpace(meta.Size), 10, 64); parseErr == nil && parsed >= 0 {
			size = parsed
		}
	}
	createdAt := s.clock.Now().UTC()
	if parsed, ok := parseGCSTime(meta.TimeCreated); ok {
		createdAt = parsed
	}

	return ports.BlobInfo{
		SHA256:      digest,
		Size:        size,
		ContentType: normalizeContentType(meta.ContentType),
		CreatedAt:   createdAt,
	}, nil
}

func (s *Store) attachAuth(ctx context.Context, req *http.Request) error {
	if s.emulatorMode || s.tokenSource == nil {
		return nil
	}
	tok, err := s.tokenSource.Token(ctx)
	if err != nil {
		return fmt.Errorf("%w: gcs authentication unavailable", ports.ErrUpstreamUnavailable)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	return nil
}

func mapGCSHTTPStatus(op string, status int) error {
	switch status {
	case http.StatusNotFound:
		return ports.ErrNotFound
	case http.StatusBadRequest:
		return fmt.Errorf("%w: gcs %s rejected request (status %d)", ports.ErrInvalidInput, op, status)
	case http.StatusConflict, http.StatusPreconditionFailed:
		return fmt.Errorf("%w: gcs %s conflict (status %d)", ports.ErrConflict, op, status)
	default:
		return fmt.Errorf("%w: gcs %s failed (status %d)", ports.ErrUpstreamUnavailable, op, status)
	}
}

// --- Staged upload buffering (RAM up to 4 MiB, temp file spill above) ---

type stagedUpload struct {
	sha256 string
	size   int64
	mem    []byte
	file   *os.File
}

func stageBodyForUpload(body io.Reader, maxBytes int64) (*stagedUpload, error) {
	hasher := sha256.New()
	var (
		memBuf bytes.Buffer
		tmp    *os.File
		total  int64
	)

	buf := make([]byte, 32<<10)
	for {
		n, readErr := body.Read(buf)
		if n > 0 {
			total += int64(n)
			if total > maxBytes {
				if tmp != nil {
					name := tmp.Name()
					_ = tmp.Close()
					_ = os.Remove(name)
				}
				return nil, fmt.Errorf("%w: blob exceeds maximum upload size", ports.ErrInvalidInput)
			}
			chunk := buf[:n]
			_, _ = hasher.Write(chunk)

			if tmp == nil && int64(memBuf.Len())+int64(n) <= memorySpillThreshold {
				_, _ = memBuf.Write(chunk)
			} else {
				if tmp == nil {
					f, createErr := os.CreateTemp("", "hugo-blob-stage-*")
					if createErr != nil {
						return nil, fmt.Errorf("gcs: create staging file: %w", createErr)
					}
					if memBuf.Len() > 0 {
						if _, wErr := f.Write(memBuf.Bytes()); wErr != nil {
							name := f.Name()
							_ = f.Close()
							_ = os.Remove(name)
							return nil, fmt.Errorf("gcs: spill staging file: %w", wErr)
						}
						memBuf.Reset()
					}
					tmp = f
				}
				if _, wErr := tmp.Write(chunk); wErr != nil {
					name := tmp.Name()
					_ = tmp.Close()
					_ = os.Remove(name)
					return nil, fmt.Errorf("gcs: write staging file: %w", wErr)
				}
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			if tmp != nil {
				name := tmp.Name()
				_ = tmp.Close()
				_ = os.Remove(name)
			}
			return nil, fmt.Errorf("gcs: read upload body: %w", readErr)
		}
	}

	return &stagedUpload{
		sha256: hex.EncodeToString(hasher.Sum(nil)),
		size:   total,
		mem:    memBuf.Bytes(),
		file:   tmp,
	}, nil
}

func (u *stagedUpload) Reader() (io.Reader, error) {
	if u.file != nil {
		if _, err := u.file.Seek(0, io.SeekStart); err != nil {
			return nil, fmt.Errorf("gcs: seek staging file: %w", err)
		}
		return u.file, nil
	}
	return bytes.NewReader(u.mem), nil
}

func (u *stagedUpload) Close() {
	if u == nil || u.file == nil {
		return
	}
	name := u.file.Name()
	_ = u.file.Close()
	_ = os.Remove(name)
	u.file = nil
}

// --- Signers ---

// RSASigner signs GCS V4 payloads using a local RSA private key (GOOG4-RSA-SHA256).
type RSASigner struct {
	email string
	key   *rsa.PrivateKey
}

// NewRSASigner constructs an RSASigner for email and key.
func NewRSASigner(email string, key *rsa.PrivateKey) *RSASigner {
	return &RSASigner{email: strings.TrimSpace(email), key: key}
}

func (s *RSASigner) AccessID() string  { return s.email }
func (s *RSASigner) Algorithm() string { return "GOOG4-RSA-SHA256" }

func (s *RSASigner) SignBytes(_ context.Context, payload []byte) ([]byte, error) {
	if s == nil || s.key == nil {
		return nil, errors.New("gcs: rsa signing key is nil")
	}
	digest := sha256.Sum256(payload)
	return rsa.SignPKCS1v15(rand.Reader, s.key, crypto.SHA256, digest[:])
}

// EmulatorHMACSigner produces V4-shaped HMAC-SHA256 signed URLs for local
// fake-gcs-server environments without requiring a GCP service account key.
type EmulatorHMACSigner struct {
	accessID string
	secret   []byte
}

// NewEmulatorHMACSigner constructs an EmulatorHMACSigner.
func NewEmulatorHMACSigner(accessID string, secret []byte) *EmulatorHMACSigner {
	cp := make([]byte, len(secret))
	copy(cp, secret)
	return &EmulatorHMACSigner{accessID: strings.TrimSpace(accessID), secret: cp}
}

func (s *EmulatorHMACSigner) AccessID() string  { return s.accessID }
func (s *EmulatorHMACSigner) Algorithm() string { return "GOOG4-HMAC-SHA256" }

func (s *EmulatorHMACSigner) SignBytes(_ context.Context, payload []byte) ([]byte, error) {
	mac := hmac.New(sha256.New, s.secret)
	_, _ = mac.Write(payload)
	return mac.Sum(nil), nil
}

// IAMSignBlobSigner delegates GCS V4 signing to Google IAM Credentials API
// (`serviceAccounts.signBlob`) so GKE Workload Identity pods sign URLs without
// static private key files.
type IAMSignBlobSigner struct {
	email    string
	endpoint string
	tokens   TokenSource
	client   *http.Client
}

// NewIAMSignBlobSigner constructs an IAMSignBlobSigner.
func NewIAMSignBlobSigner(email, endpoint string, tokens TokenSource, client *http.Client) *IAMSignBlobSigner {
	if strings.TrimSpace(endpoint) == "" {
		endpoint = DefaultIAMCredentialsEndpoint
	}
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	return &IAMSignBlobSigner{
		email:    strings.TrimSpace(email),
		endpoint: strings.TrimRight(strings.TrimSpace(endpoint), "/"),
		tokens:   tokens,
		client:   client,
	}
}

func (s *IAMSignBlobSigner) AccessID() string  { return s.email }
func (s *IAMSignBlobSigner) Algorithm() string { return "GOOG4-RSA-SHA256" }

func (s *IAMSignBlobSigner) SignBytes(ctx context.Context, payload []byte) ([]byte, error) {
	if s.tokens == nil {
		return nil, errors.New("gcs: token source required for IAM signBlob")
	}
	tok, err := s.tokens.Token(ctx)
	if err != nil {
		return nil, errors.New("gcs: acquire IAM token failed")
	}
	body, err := json.Marshal(map[string]string{
		"payload": base64.StdEncoding.EncodeToString(payload),
	})
	if err != nil {
		return nil, err
	}
	signURL := fmt.Sprintf("%s/v1/projects/-/serviceAccounts/%s:signBlob", s.endpoint, url.PathEscape(s.email))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, signURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, errors.New("gcs: IAM signBlob transport error")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("gcs: IAM signBlob status %d", resp.StatusCode)
	}
	var out struct {
		SignedBlob string `json:"signedBlob"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out); err != nil {
		return nil, errors.New("gcs: decode IAM signBlob response failed")
	}
	return base64.StdEncoding.DecodeString(out.SignedBlob)
}

// --- Token Sources ---

// MetadataTokenSource fetches cached OAuth2 access tokens from the GCE/GKE metadata server.
type MetadataTokenSource struct {
	tokenURL string
	client   *http.Client
	clock    ports.Clock

	mu      sync.Mutex
	token   string
	expires time.Time
}

// NewMetadataTokenSource creates a cached GCE metadata token source.
func NewMetadataTokenSource(tokenURL string, client *http.Client, clk ports.Clock) *MetadataTokenSource {
	if strings.TrimSpace(tokenURL) == "" {
		tokenURL = DefaultMetadataTokenURL
	}
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	if clk == nil {
		clk = ports.RealClock{}
	}
	return &MetadataTokenSource{tokenURL: tokenURL, client: client, clock: clk}
}

func (m *MetadataTokenSource) Token(ctx context.Context) (string, error) {
	now := m.clock.Now().UTC()
	m.mu.Lock()
	if m.token != "" && now.Before(m.expires.Add(-time.Minute)) {
		tok := m.token
		m.mu.Unlock()
		return tok, nil
	}
	m.mu.Unlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.tokenURL, nil)
	if err != nil {
		return "", errors.New("gcs: build metadata token request failed")
	}
	req.Header.Set("Metadata-Flavor", "Google")

	resp, err := m.client.Do(req)
	if err != nil {
		return "", errors.New("gcs: metadata server unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return "", fmt.Errorf("gcs: metadata token status %d", resp.StatusCode)
	}
	var payload struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&payload); err != nil {
		return "", errors.New("gcs: decode metadata token failed")
	}
	if strings.TrimSpace(payload.AccessToken) == "" {
		return "", errors.New("gcs: empty metadata access token")
	}
	ttl := time.Duration(payload.ExpiresIn) * time.Second
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}

	m.mu.Lock()
	m.token = payload.AccessToken
	m.expires = now.Add(ttl)
	m.mu.Unlock()
	return payload.AccessToken, nil
}

// ServiceAccountTokenSource exchanges RSA-signed JWT assertions for Google OAuth2 tokens.
type ServiceAccountTokenSource struct {
	email    string
	key      *rsa.PrivateKey
	tokenURI string
	client   *http.Client
	clock    ports.Clock

	mu      sync.Mutex
	token   string
	expires time.Time
}

// NewServiceAccountTokenSource creates an OAuth2 token source from a service account key.
func NewServiceAccountTokenSource(email string, key *rsa.PrivateKey, tokenURI string, client *http.Client, clk ports.Clock) *ServiceAccountTokenSource {
	if strings.TrimSpace(tokenURI) == "" {
		tokenURI = "https://oauth2.googleapis.com/token"
	}
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	if clk == nil {
		clk = ports.RealClock{}
	}
	return &ServiceAccountTokenSource{
		email:    strings.TrimSpace(email),
		key:      key,
		tokenURI: strings.TrimSpace(tokenURI),
		client:   client,
		clock:    clk,
	}
}

func (s *ServiceAccountTokenSource) Token(ctx context.Context) (string, error) {
	now := s.clock.Now().UTC()
	s.mu.Lock()
	if s.token != "" && now.Before(s.expires.Add(-time.Minute)) {
		tok := s.token
		s.mu.Unlock()
		return tok, nil
	}
	s.mu.Unlock()

	hdr, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT"})
	claims, _ := json.Marshal(map[string]any{
		"iss":   s.email,
		"scope": gcsStorageScope,
		"aud":   s.tokenURI,
		"iat":   now.Unix(),
		"exp":   now.Add(time.Hour).Unix(),
	})
	signingInput := base64.RawURLEncoding.EncodeToString(hdr) + "." + base64.RawURLEncoding.EncodeToString(claims)
	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, s.key, crypto.SHA256, digest[:])
	if err != nil {
		return "", errors.New("gcs: sign service account JWT failed")
	}
	assertion := signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)

	form := url.Values{
		"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"},
		"assertion":  {assertion},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.tokenURI, strings.NewReader(form.Encode()))
	if err != nil {
		return "", errors.New("gcs: build oauth token request failed")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := s.client.Do(req)
	if err != nil {
		return "", errors.New("gcs: oauth token endpoint unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return "", fmt.Errorf("gcs: oauth token status %d", resp.StatusCode)
	}
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&out); err != nil || strings.TrimSpace(out.AccessToken) == "" {
		return "", errors.New("gcs: invalid oauth token response")
	}
	ttl := time.Duration(out.ExpiresIn) * time.Second
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}

	s.mu.Lock()
	s.token = out.AccessToken
	s.expires = now.Add(ttl)
	s.mu.Unlock()
	return out.AccessToken, nil
}

// --- Helpers ---

func parseServiceAccountJSON(raw []byte) (*serviceAccountKey, error) {
	var sa serviceAccountKey
	if err := json.Unmarshal(raw, &sa); err != nil {
		return nil, err
	}
	if strings.TrimSpace(sa.ClientEmail) == "" {
		return nil, errors.New("missing client_email")
	}
	return &sa, nil
}

func parseRSAPrivateKey(pemBytes []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, errors.New("invalid PEM block")
	}
	if k, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		if rk, ok := k.(*rsa.PrivateKey); ok {
			return rk, nil
		}
		return nil, errors.New("PKCS8 key is not RSA")
	}
	return x509.ParsePKCS1PrivateKey(block.Bytes)
}

func normalizeBaseURL(raw string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return "", errors.New("empty URL")
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "http://" + trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", errors.New("malformed URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", errors.New("unsupported scheme")
	}
	if u.User != nil {
		return "", errors.New("userinfo not permitted in GCS endpoint URL")
	}
	return strings.TrimRight(u.String(), "/"), nil
}

// DefaultEmulatorPublicEndpoint derives a host-reachable public signing base URL
// from an emulator endpoint when STORAGE_PUBLIC_URL / PublicEndpoint is unset.
// Internal single-label Docker service hostnames (such as `fake-gcs-server:4443`)
// are rewritten to `127.0.0.1:<port>` so signed URLs work from host browsers and
// `make verify`, while loopback addresses, IP literals, and FQDNs are preserved.
func DefaultEmulatorPublicEndpoint(emulatorHost string) string {
	normalized, err := normalizeBaseURL(emulatorHost)
	if err != nil {
		return strings.TrimSpace(emulatorHost)
	}
	u, err := url.Parse(normalized)
	if err != nil {
		return normalized
	}
	host := u.Hostname()
	if host == "" ||
		strings.EqualFold(host, "localhost") ||
		net.ParseIP(host) != nil ||
		strings.Contains(host, ".") {
		return normalized
	}
	if port := u.Port(); port != "" {
		u.Host = net.JoinHostPort("127.0.0.1", port)
	} else {
		u.Host = "127.0.0.1"
	}
	return strings.TrimRight(u.String(), "/")
}

type resolvableSigner interface {
	URLSigner
	Resolve(ctx context.Context) (URLSigner, error)
}

// lazyWorkloadIdentitySigner defers GKE/GCE Workload Identity service-account
// email discovery until the first signing request, caching the resolved
// IAMSignBlobSigner on success and retrying cleanly after transient failures.
type lazyWorkloadIdentitySigner struct {
	emailURL    string
	iamEndpoint string
	tokens      TokenSource
	client      *http.Client

	mu       sync.Mutex
	resolved URLSigner
}

func newLazyWorkloadIdentitySigner(emailURL, iamEndpoint string, tokens TokenSource, client *http.Client) *lazyWorkloadIdentitySigner {
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	return &lazyWorkloadIdentitySigner{
		emailURL:    emailURL,
		iamEndpoint: iamEndpoint,
		tokens:      tokens,
		client:      client,
	}
}

func (s *lazyWorkloadIdentitySigner) AccessID() string {
	s.mu.Lock()
	resolved := s.resolved
	s.mu.Unlock()
	if resolved != nil {
		return resolved.AccessID()
	}
	return ""
}

func (s *lazyWorkloadIdentitySigner) Algorithm() string {
	return "GOOG4-RSA-SHA256"
}

func (s *lazyWorkloadIdentitySigner) SignBytes(ctx context.Context, payload []byte) ([]byte, error) {
	resolved, err := s.Resolve(ctx)
	if err != nil {
		return nil, err
	}
	return resolved.SignBytes(ctx, payload)
}

func (s *lazyWorkloadIdentitySigner) Resolve(ctx context.Context) (URLSigner, error) {
	s.mu.Lock()
	if s.resolved != nil {
		resolved := s.resolved
		s.mu.Unlock()
		return resolved, nil
	}
	s.mu.Unlock()

	email, err := resolveMetadataServiceAccountEmail(ctx, s.emailURL, s.client)
	if err != nil {
		return nil, fmt.Errorf("%w: GCS URL signer unavailable; set GCS_SIGNING_EMAIL or run under Workload Identity", ports.ErrUpstreamUnavailable)
	}
	var resolved URLSigner = NewIAMSignBlobSigner(email, s.iamEndpoint, s.tokens, s.client)

	s.mu.Lock()
	if s.resolved == nil {
		s.resolved = resolved
	} else {
		resolved = s.resolved
	}
	s.mu.Unlock()
	return resolved, nil
}

func resolveMetadataServiceAccountEmail(ctx context.Context, emailURL string, client *http.Client) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, metadataEmailTimeout)
		defer cancel()
	}
	if client == nil {
		client = &http.Client{Timeout: metadataEmailTimeout}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, emailURL, nil)
	if err != nil {
		return "", errors.New("gcs: build metadata email request failed")
	}
	req.Header.Set("Metadata-Flavor", "Google")

	resp, err := client.Do(req)
	if err != nil {
		return "", errors.New("gcs: metadata email endpoint unavailable")
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return "", fmt.Errorf("gcs: metadata email status %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1024))
	if err != nil {
		return "", errors.New("gcs: read metadata email failed")
	}
	email := strings.TrimSpace(string(raw))
	if len(email) < 3 || len(email) > 254 || !strings.Contains(email, "@") || strings.ContainsAny(email, " \t\r\n/") {
		return "", errors.New("gcs: invalid service account email from metadata server")
	}
	return email, nil
}

func validateUploadID(id string) error {
	if len(id) < 8 || len(id) > 64 {
		return fmt.Errorf("%w: invalid upload_id length", ports.ErrInvalidInput)
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		ok := (c >= '0' && c <= '9') ||
			(c >= 'a' && c <= 'z') ||
			(c >= 'A' && c <= 'Z') ||
			c == '_' || c == '-'
		if !ok {
			return fmt.Errorf("%w: invalid upload_id characters", ports.ErrInvalidInput)
		}
	}
	return nil
}

func isValidBucketName(bucket string) bool {
	if len(bucket) < 3 || len(bucket) > 222 {
		return false
	}
	if strings.Contains(bucket, "..") {
		return false
	}
	for i := 0; i < len(bucket); i++ {
		c := bucket[i]
		isAlnum := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		isSep := c == '-' || c == '_' || c == '.'
		if !isAlnum && !isSep {
			return false
		}
		if (i == 0 || i == len(bucket)-1) && !isAlnum {
			return false
		}
	}
	return true
}

func validateAccountID(acct string) error {
	if acct == "" || len(acct) > 64 {
		return fmt.Errorf("%w: invalid account_id", ports.ErrInvalidInput)
	}
	for i := 0; i < len(acct); i++ {
		c := acct[i]
		ok := (c >= '0' && c <= '9') ||
			(c >= 'a' && c <= 'z') ||
			(c >= 'A' && c <= 'Z') ||
			c == '_' || c == '-'
		if !ok {
			return fmt.Errorf("%w: invalid account_id characters", ports.ErrInvalidInput)
		}
	}
	return nil
}

func normalizeContentType(ct string) string {
	trimmed := strings.TrimSpace(ct)
	if trimmed == "" {
		return DefaultContentType
	}
	// Strip control characters to prevent HTTP header injection.
	if strings.ContainsAny(trimmed, "\r\n") {
		return DefaultContentType
	}
	return trimmed
}

func encodeGCSPath(bucket, objectKey string) string {
	segs := strings.Split(objectKey, "/")
	escaped := make([]string, 0, len(segs)+1)
	escaped = append(escaped, rfc3986Escape(bucket))
	for _, seg := range segs {
		escaped = append(escaped, rfc3986Escape(seg))
	}
	return "/" + strings.Join(escaped, "/")
}

func encodeCanonicalQuery(params [][2]string) string {
	parts := make([]string, 0, len(params))
	for _, kv := range params {
		parts = append(parts, rfc3986Escape(kv[0])+"="+rfc3986Escape(kv[1]))
	}
	return strings.Join(parts, "&")
}

// rfc3986Escape percent-encodes s per RFC 3986 (spaces as %20, not +).
func rfc3986Escape(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') ||
			(c >= 'a' && c <= 'z') ||
			(c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func collapseHeaderSpaces(v string) string {
	fields := strings.Fields(strings.TrimSpace(v))
	return strings.Join(fields, " ")
}

func parseGCSTime(raw string) (time.Time, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return t.UTC(), true
	}
	if t, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return t.UTC(), true
	}
	return time.Time{}, false
}

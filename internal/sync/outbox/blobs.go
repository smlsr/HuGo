// Package outbox implements hugod's batched, idempotent event upload pump and
// pre-event signed-URL blob uploader (docs/spec/DESIGN.md §6,
// docs/spec/DOMAIN-FLOWS.md F4, SYNC-OUTBOX).
package outbox

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	nooptrace "go.opentelemetry.io/otel/trace/noop"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/telemetry"
	tunnelclient "github.com/hugo-ai/hugo/internal/tunnel/client"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultBlobUploadTimeout bounds a single signed-URL PUT upload.
	DefaultBlobUploadTimeout = 2 * time.Minute

	// DefaultMaxCachedBlobs caps the in-memory uploaded-SHA cache to keep
	// memory bounded across long-running hugod sessions.
	DefaultMaxCachedBlobs = 10000

	maxSignedURLResponseBytes = 64 << 10
	defaultBlobContentType    = "application/octet-stream"
)

var (
	// ErrInvalidSignedURL indicates the cloud returned an empty or malformed
	// signed upload URL for a blob that does not yet exist remotely.
	ErrInvalidSignedURL = errors.New("sync/outbox: invalid signed upload URL")

	// ErrBlobUploadFailed indicates the signed-URL PUT request returned a
	// non-2xx HTTP status.
	ErrBlobUploadFailed = errors.New("sync/outbox: blob upload failed")
)

// BlobRef identifies a content-addressed blob cited by an event envelope.
type BlobRef struct {
	SHA256      string
	ContentType string
}

// LocalBlobSource reads content-addressed blobs stored locally on the bot.
// Any ports.Blobs implementation satisfies this interface directly.
type LocalBlobSource interface {
	Get(ctx context.Context, sha256 string) (io.ReadCloser, ports.BlobInfo, error)
}

// SignedURLRequester requests a pre-signed upload URL from hugo-cloud for a
// content-addressed blob. Any ports.Blobs implementation satisfies this
// interface directly.
type SignedURLRequester interface {
	SignedUploadURL(ctx context.Context, req ports.SignedUploadRequest) (ports.SignedURL, error)
}

// BlobUploaderConfig configures a BlobUploader.
type BlobUploaderConfig struct {
	// Local reads blob bytes from the bot's local content-addressed store (required).
	Local LocalBlobSource

	// Signer requests signed upload URLs from hugo-cloud (required).
	Signer SignedURLRequester

	// HTTPClient performs the signed-URL PUT upload (defaults to an HTTP client
	// with DefaultBlobUploadTimeout).
	HTTPClient *http.Client

	// UploadTimeout bounds each signed-URL PUT request (default 2m).
	UploadTimeout time.Duration

	// MaxCachedBlobs caps the in-memory session dedupe cache (default 10,000).
	MaxCachedBlobs int

	// Tracer optionally records sync.outbox.blob_upload spans.
	Tracer trace.Tracer

	// Logger receives structured tun.sync_outbox logs (never signed URL tokens).
	Logger *slog.Logger
}

// BlobUploader uploads blobs referenced by outgoing events to cloud signed URLs
// strictly before the citing event batch is transmitted over the sync stream.
type BlobUploader struct {
	local      LocalBlobSource
	signer     SignedURLRequester
	httpClient *http.Client
	timeout    time.Duration
	maxCached  int
	tracer     trace.Tracer
	logger     *slog.Logger

	mu       sync.Mutex
	uploaded map[string]struct{}
}

// NewBlobUploader validates cfg and constructs a BlobUploader.
func NewBlobUploader(cfg BlobUploaderConfig) (*BlobUploader, error) {
	if cfg.Local == nil {
		return nil, fmt.Errorf("%w: local blob source is required", ports.ErrInvalidInput)
	}
	if cfg.Signer == nil {
		return nil, fmt.Errorf("%w: signed URL requester is required", ports.ErrInvalidInput)
	}
	timeout := cfg.UploadTimeout
	if timeout <= 0 {
		timeout = DefaultBlobUploadTimeout
	}
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: timeout}
	}
	maxCached := cfg.MaxCachedBlobs
	if maxCached <= 0 {
		maxCached = DefaultMaxCachedBlobs
	}
	tracer := cfg.Tracer
	if tracer == nil {
		tracer = nooptrace.NewTracerProvider().Tracer(telemetry.InstrumentationName)
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &BlobUploader{
		local:      cfg.Local,
		signer:     cfg.Signer,
		httpClient: httpClient,
		timeout:    timeout,
		maxCached:  maxCached,
		tracer:     tracer,
		logger:     logger,
		uploaded:   make(map[string]struct{}),
	}, nil
}

// EnsureBatchBlobs extracts every content-addressed blob referenced by batch
// and uploads any missing blobs to their cloud signed URLs before returning.
// Returns the number of blobs newly uploaded via HTTP PUT (excluding deduped
// blobs where exists=true or already uploaded in this session).
func (u *BlobUploader) EnsureBatchBlobs(ctx context.Context, batch []gen.EventEnvelope) (int, error) {
	if u == nil || len(batch) == 0 {
		return 0, nil
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return 0, err
	}
	refs := ExtractBatchBlobRefs(batch)
	if len(refs) == 0 {
		return 0, nil
	}
	uploadedCount := 0
	for _, ref := range refs {
		uploaded, err := u.EnsureBlob(ctx, accountID, ref)
		if err != nil {
			return uploadedCount, err
		}
		if uploaded {
			uploadedCount++
		}
	}
	return uploadedCount, nil
}

// EnsureBlob ensures a single content-addressed blob is present in cloud object
// storage for accountID. It returns (true, nil) when it performed an HTTP
// upload and (false, nil) when the blob was already present (cached or
// deduplicated via SignedURL.Exists).
func (u *BlobUploader) EnsureBlob(ctx context.Context, accountID string, ref BlobRef) (bool, error) {
	if u == nil {
		return false, nil
	}
	sha := strings.ToLower(strings.TrimSpace(ref.SHA256))
	if !ports.IsValidSHA256(sha) {
		return false, fmt.Errorf("%w: invalid blob sha256", ports.ErrInvalidInput)
	}
	cacheKey := accountID + ":" + sha
	if u.isCached(cacheKey) {
		return false, nil
	}

	ctx, span := u.tracer.Start(ctx, "sync.outbox.blob_upload")
	defer span.End()

	rc, info, err := u.local.Get(ctx, sha)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "local_read_failed")
		return false, fmt.Errorf("sync/outbox: read local blob %s: %w", sha[:12], err)
	}
	data, readErr := io.ReadAll(rc)
	_ = rc.Close()
	if readErr != nil {
		span.RecordError(readErr)
		span.SetStatus(codes.Error, "local_read_failed")
		return false, fmt.Errorf("sync/outbox: read local blob body %s: %w", sha[:12], readErr)
	}

	sum := sha256.Sum256(data)
	actualSHA := hex.EncodeToString(sum[:])
	if actualSHA != sha {
		err := fmt.Errorf("%w: local blob %s corrupted", ports.ErrDigestMismatch, sha[:12])
		span.RecordError(err)
		span.SetStatus(codes.Error, "digest_mismatch")
		return false, err
	}

	contentType := firstNonEmpty(info.ContentType, ref.ContentType, defaultBlobContentType)
	size := int64(len(data))

	signed, err := u.signer.SignedUploadURL(ctx, ports.SignedUploadRequest{
		SHA256:      sha,
		Size:        size,
		ContentType: contentType,
	})
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "signed_url_failed")
		return false, fmt.Errorf("sync/outbox: request signed upload URL for %s: %w", sha[:12], err)
	}

	if signed.Exists {
		u.markCached(cacheKey)
		span.SetAttributes(attribute.Bool("blob.deduped", true))
		return false, nil
	}

	rawURL := strings.TrimSpace(signed.URL)
	if rawURL == "" {
		span.RecordError(ErrInvalidSignedURL)
		span.SetStatus(codes.Error, "empty_signed_url")
		return false, fmt.Errorf("%w: empty URL for blob %s", ErrInvalidSignedURL, sha[:12])
	}
	parsedURL, err := url.Parse(rawURL)
	if err != nil || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") || parsedURL.Host == "" {
		span.RecordError(ErrInvalidSignedURL)
		span.SetStatus(codes.Error, "malformed_signed_url")
		return false, fmt.Errorf("%w: malformed URL for blob %s", ErrInvalidSignedURL, sha[:12])
	}

	method := strings.ToUpper(strings.TrimSpace(signed.Method))
	if method == "" {
		method = http.MethodPut
	}

	uploadCtx := ctx
	var cancel context.CancelFunc
	if u.timeout > 0 {
		uploadCtx, cancel = context.WithTimeout(ctx, u.timeout)
		defer cancel()
	}

	req, err := http.NewRequestWithContext(uploadCtx, method, rawURL, bytes.NewReader(data))
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "request_build_failed")
		return false, fmt.Errorf("sync/outbox: build upload request for %s: %w", sha[:12], sanitizeURLHost(err, parsedURL))
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", contentType)
	for k, v := range signed.Headers {
		if strings.TrimSpace(k) != "" {
			req.Header.Set(k, v)
		}
	}

	resp, err := u.httpClient.Do(req)
	if err != nil {
		sanitized := sanitizeURLHost(err, parsedURL)
		span.RecordError(sanitized)
		span.SetStatus(codes.Error, "upload_transport_error")
		return false, fmt.Errorf("sync/outbox: upload blob %s: %w", sha[:12], sanitized)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		uploadErr := fmt.Errorf("%w: blob %s returned HTTP %d", ErrBlobUploadFailed, sha[:12], resp.StatusCode)
		span.RecordError(uploadErr)
		span.SetStatus(codes.Error, "upload_http_error")
		return false, uploadErr
	}

	u.markCached(cacheKey)
	span.SetAttributes(attribute.Bool("blob.deduped", false))
	u.logger.InfoContext(ctx, LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", "blob_uploaded"),
		slog.Int64("bytes", size),
	)
	return true, nil
}

func (u *BlobUploader) isCached(key string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	_, ok := u.uploaded[key]
	return ok
}

func (u *BlobUploader) markCached(key string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if len(u.uploaded) >= u.maxCached {
		clear(u.uploaded)
	}
	u.uploaded[key] = struct{}{}
}

// ExtractBatchBlobRefs extracts all deduplicated content-addressed blob
// references cited by events in batch, preserving first-seen order.
func ExtractBatchBlobRefs(batch []gen.EventEnvelope) []BlobRef {
	if len(batch) == 0 {
		return nil
	}
	seen := make(map[string]int)
	var out []BlobRef
	add := func(ref BlobRef) {
		if idx, exists := seen[ref.SHA256]; exists {
			if out[idx].ContentType == "" && ref.ContentType != "" {
				out[idx].ContentType = ref.ContentType
			}
			return
		}
		seen[ref.SHA256] = len(out)
		out = append(out, ref)
	}
	for _, env := range batch {
		for _, ref := range ExtractEventBlobRefs(env) {
			add(ref)
		}
	}
	return out
}

// ExtractEventBlobRefs extracts deduplicated content-addressed blob references
// cited by a single EventEnvelope.
func ExtractEventBlobRefs(env gen.EventEnvelope) []BlobRef {
	if len(env.Data) == 0 {
		return nil
	}
	seen := make(map[string]int)
	var out []BlobRef
	add := func(rawRef, mimeType string) {
		sha, ok := ParseBlobRef(rawRef)
		if !ok {
			return
		}
		ct := strings.TrimSpace(mimeType)
		if idx, exists := seen[sha]; exists {
			if out[idx].ContentType == "" && ct != "" {
				out[idx].ContentType = ct
			}
			return
		}
		seen[sha] = len(out)
		out = append(out, BlobRef{SHA256: sha, ContentType: ct})
	}

	switch gen.EventType(env.Type) {
	case gen.EventTypeMessageCreated:
		var msg gen.MessageCreatedEvent
		if json.Unmarshal(env.Data, &msg) == nil {
			for _, b := range msg.Blocks {
				if strings.EqualFold(strings.TrimSpace(b.Kind), "tool_call") {
					continue
				}
				add(b.Ref, b.MIMEType)
			}
		}
	case gen.EventTypeToolFinished:
		var tf gen.ToolFinishedEvent
		if json.Unmarshal(env.Data, &tf) == nil {
			add(tf.ResultRef, "")
		}
	case gen.EventTypeSkillScriptExecuted:
		var se gen.SkillScriptExecutedEvent
		if json.Unmarshal(env.Data, &se) == nil {
			add(se.OutputSHA, "")
		}
	}

	var raw any
	if json.Unmarshal(env.Data, &raw) == nil {
		walkBlobJSON(raw, add)
	}
	return out
}

var blobRefJSONKeys = map[string]struct{}{
	"blob_sha256":       {},
	"blob_sha":          {},
	"blob_ref":          {},
	"blob_key":          {},
	"blob_refs":         {},
	"artifact_ref":      {},
	"artifact_refs":     {},
	"attachment_ref":    {},
	"attachment_refs":   {},
	"screenshot_sha256": {},
	"screenshot_ref":    {},
	"frame_sha256":      {},
	"frame_refs":        {},
	"output_sha":        {},
	"result_ref":        {},
	"ref":               {},
}

func walkBlobJSON(v any, add func(rawRef, mimeType string)) {
	switch node := v.(type) {
	case map[string]any:
		kind, _ := node["kind"].(string)
		mimeType, _ := node["mime_type"].(string)
		if mimeType == "" {
			mimeType, _ = node["content_type"].(string)
		}
		for k, child := range node {
			lk := strings.ToLower(strings.TrimSpace(k))
			if lk == "ref" && strings.EqualFold(strings.TrimSpace(kind), "tool_call") {
				continue
			}
			if _, isBlobKey := blobRefJSONKeys[lk]; isBlobKey {
				switch c := child.(type) {
				case string:
					add(c, mimeType)
				case []any:
					for _, elem := range c {
						if s, ok := elem.(string); ok {
							add(s, mimeType)
						} else {
							walkBlobJSON(elem, add)
						}
					}
				default:
					walkBlobJSON(child, add)
				}
				continue
			}
			walkBlobJSON(child, add)
		}
	case []any:
		for _, elem := range node {
			walkBlobJSON(elem, add)
		}
	}
}

// ParseBlobRef normalizes a blob reference string into its 64-character
// lowercase hex SHA-256 digest. Supported formats:
//   - `<64-hex>`
//   - `sha256:<64-hex>`
//   - `blob://<64-hex>` or `blob://.../<64-hex>`
//   - `blobs/<64-hex>` or `.../blobs/<64-hex>`
func ParseBlobRef(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	low := strings.ToLower(s)
	if ports.IsValidSHA256(low) {
		return low, true
	}
	if strings.HasPrefix(low, "sha256:") {
		candidate := strings.TrimPrefix(low, "sha256:")
		if ports.IsValidSHA256(candidate) {
			return candidate, true
		}
		return "", false
	}
	if strings.HasPrefix(low, "blob://") {
		rest := strings.TrimPrefix(low, "blob://")
		rest = strings.TrimRight(rest, "/")
		candidate := path.Base(rest)
		if ports.IsValidSHA256(candidate) {
			return candidate, true
		}
		return "", false
	}
	if strings.HasPrefix(low, "blobs/") || strings.Contains(low, "/blobs/") {
		candidate := path.Base(strings.TrimRight(low, "/"))
		if ports.IsValidSHA256(candidate) {
			return candidate, true
		}
		return "", false
	}
	return "", false
}

// DirBlobSource reads local content-addressed blobs from a confined directory
// (e.g. ~/.hugo/blobs/<sha256>) using os.OpenRoot to prevent path traversal.
type DirBlobSource struct {
	dir string
}

// NewDirBlobSource constructs a LocalBlobSource backed by dir.
func NewDirBlobSource(dir string) *DirBlobSource {
	return &DirBlobSource{dir: strings.TrimSpace(dir)}
}

// Get opens <dir>/<sha256> strictly confined inside dir.
func (d *DirBlobSource) Get(ctx context.Context, sha string) (io.ReadCloser, ports.BlobInfo, error) {
	if _, err := ports.RequireAccount(ctx); err != nil {
		return nil, ports.BlobInfo{}, err
	}
	sha = strings.ToLower(strings.TrimSpace(sha))
	if !ports.IsValidSHA256(sha) {
		return nil, ports.BlobInfo{}, fmt.Errorf("%w: invalid sha256", ports.ErrInvalidInput)
	}
	if d == nil || d.dir == "" {
		return nil, ports.BlobInfo{}, ports.ErrNotFound
	}
	root, err := os.OpenRoot(d.dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ports.BlobInfo{}, ports.ErrNotFound
		}
		return nil, ports.BlobInfo{}, fmt.Errorf("sync/outbox: open blob dir: %w", err)
	}
	f, err := root.Open(sha)
	if err != nil {
		_ = root.Close()
		if errors.Is(err, os.ErrNotExist) {
			return nil, ports.BlobInfo{}, ports.ErrNotFound
		}
		return nil, ports.BlobInfo{}, fmt.Errorf("sync/outbox: open local blob %s: %w", sha[:12], err)
	}
	st, statErr := f.Stat()
	if statErr != nil {
		_ = f.Close()
		_ = root.Close()
		return nil, ports.BlobInfo{}, fmt.Errorf("sync/outbox: stat local blob %s: %w", sha[:12], statErr)
	}
	return &rootFileCloser{File: f, root: root}, ports.BlobInfo{
		SHA256:      sha,
		Size:        st.Size(),
		ContentType: defaultBlobContentType,
		CreatedAt:   st.ModTime().UTC(),
	}, nil
}

type rootFileCloser struct {
	*os.File
	root *os.Root
}

func (r *rootFileCloser) Close() error {
	fErr := r.File.Close()
	rErr := r.root.Close()
	if fErr != nil {
		return fErr
	}
	return rErr
}

// HTTPSignedURLClient requests signed blob upload URLs from hugo-cloud's
// `POST /api/v1/blobs/uploads` endpoint.
type HTTPSignedURLClient struct {
	baseURL    string
	credential string
	httpClient *http.Client
}

// NewHTTPSignedURLClient constructs an HTTPSignedURLClient targeting cloudBaseURL.
// WS(S) tunnel URLs and trailing `/api/v1` or `/api/v1/tunnel` suffixes are
// normalized to their HTTP(S) API base URL.
func NewHTTPSignedURLClient(cloudBaseURL, credential string, httpClient *http.Client) (*HTTPSignedURLClient, error) {
	baseURL, ok := ResolveCloudBaseURL(cloudBaseURL)
	if !ok {
		return nil, fmt.Errorf("%w: invalid cloud base URL", ports.ErrInvalidInput)
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	return &HTTPSignedURLClient{
		baseURL:    baseURL,
		credential: strings.TrimSpace(credential),
		httpClient: httpClient,
	}, nil
}

// ResolveCloudBaseURL normalizes an HTTP(S) or WS(S) cloud/API/tunnel URL into
// its canonical HTTP(S) API base URL (without trailing `/api/v1` or
// `/api/v1/tunnel`) suitable for calling `POST <base>/api/v1/blobs/uploads`.
func ResolveCloudBaseURL(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	u, err := url.Parse(trimmed)
	if err != nil || strings.TrimSpace(u.Host) == "" || strings.TrimSpace(u.Hostname()) == "" {
		return "", false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		u.Scheme = strings.ToLower(u.Scheme)
	case "ws":
		u.Scheme = "http"
	case "wss":
		u.Scheme = "https"
	default:
		return "", false
	}
	p := strings.TrimRight(u.Path, "/")
	switch {
	case strings.HasSuffix(p, tunnelclient.TunnelPath):
		p = strings.TrimSuffix(p, tunnelclient.TunnelPath)
	case strings.HasSuffix(p, "/api/v1"):
		p = strings.TrimSuffix(p, "/api/v1")
	}
	u.Path = strings.TrimRight(p, "/")
	u.RawPath = ""
	u.RawQuery = ""
	u.Fragment = ""
	u.User = nil
	return strings.TrimRight(u.String(), "/"), true
}

type jwtAudienceList []string

func (a *jwtAudienceList) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*a = nil
		return nil
	}
	var single string
	if err := json.Unmarshal(data, &single); err == nil {
		if strings.TrimSpace(single) != "" {
			*a = jwtAudienceList{strings.TrimSpace(single)}
		}
		return nil
	}
	var list []string
	if err := json.Unmarshal(data, &list); err != nil {
		return err
	}
	out := make([]string, 0, len(list))
	for _, s := range list {
		if strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	*a = out
	return nil
}

type cloudJWTClaims struct {
	Issuer    string          `json:"iss"`
	Audience  jwtAudienceList `json:"aud"`
	TunnelURL string          `json:"tunnel_url"`
	APIURL    string          `json:"api_url"`
}

func parseCloudJWTClaims(token string) (cloudJWTClaims, bool) {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 || parts[1] == "" {
		return cloudJWTClaims{}, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		payload, err = base64.URLEncoding.DecodeString(parts[1])
		if err != nil {
			return cloudJWTClaims{}, false
		}
	}
	var claims cloudJWTClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return cloudJWTClaims{}, false
	}
	return claims, true
}

// resolveCloudSyncConfig extracts the cloud HTTP(S) base URL and device
// credential bearer token for hugod's wired outbox blob uploader without
// touching or logging secret values.
func resolveCloudSyncConfig(a *app.App) (cloudBaseURL, credential string) {
	if a == nil {
		return "", ""
	}
	if a.Secrets != nil {
		if rawCred, err := a.Secrets.Get(context.Background(), tunnelclient.DeviceCredentialSecretRef); err == nil {
			cred := strings.TrimSpace(rawCred)
			if cred != "" && cred != tunnelclient.RevokedSecretSentinel {
				credential = cred
			}
		}
	}

	var meta tunnelclient.DeviceFile
	if dir := strings.TrimSpace(a.Config.DataDir); dir != "" {
		if data, err := os.ReadFile(filepath.Join(dir, tunnelclient.DeviceConfigFile)); err == nil {
			_ = json.Unmarshal(data, &meta)
		}
	}

	candidates := []string{
		meta.CloudURL,
		meta.TunnelURL,
		os.Getenv("HUGO_CLOUD_URL"),
		os.Getenv("HUGO_API_URL"),
		os.Getenv("HUGO_API_BASE_URL"),
		os.Getenv("HUGO_TUNNEL_URL"),
	}
	if claims, ok := parseCloudJWTClaims(credential); ok {
		candidates = append(candidates, claims.APIURL)
		candidates = append(candidates, claims.Audience...)
		if resolvedIss, ok := tunnelclient.ResolveIssuerTunnelURL(claims.Issuer); ok {
			candidates = append(candidates, resolvedIss)
		}
		candidates = append(candidates, claims.TunnelURL)
	}

	for _, cand := range candidates {
		if base, ok := ResolveCloudBaseURL(cand); ok {
			return base, credential
		}
	}
	return "", credential
}

func isProdEnv(v string) bool {
	s := strings.ToLower(strings.TrimSpace(v))
	return s == "prod" || s == "production"
}

func isLocalDevHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "localhost" || h == "127.0.0.1" || h == "::1" ||
		h == "localtest.me" || strings.HasSuffix(h, ".localtest.me")
}

type hostScopedTransport struct {
	isProd bool
	strict *http.Transport
	local  *http.Transport
}

func (t *hostScopedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if !t.isProd && req != nil && req.URL != nil && isLocalDevHost(req.URL.Hostname()) {
		return t.local.RoundTrip(req)
	}
	return t.strict.RoundTrip(req)
}

func (t *hostScopedTransport) CloseIdleConnections() {
	t.strict.CloseIdleConnections()
	t.local.CloseIdleConnections()
}

func newCloudHTTPClient(env string, timeout time.Duration) *http.Client {
	isProd := isProdEnv(env)
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	strictTr := &http.Transport{
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
		DialContext:     dialer.DialContext,
	}
	if isProd {
		return &http.Client{
			Transport: strictTr,
			Timeout:   timeout,
		}
	}
	localTr := &http.Transport{
		TLSClientConfig: &tls.Config{
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: true, // #nosec G402 -- non-prod localtest.me/loopback self-signed TLS only
		},
		DialContext: func(dialCtx context.Context, network, addr string) (net.Conn, error) {
			if h, p, splitErr := net.SplitHostPort(addr); splitErr == nil {
				lh := strings.ToLower(h)
				if lh == "localtest.me" || strings.HasSuffix(lh, ".localtest.me") {
					return dialer.DialContext(dialCtx, network, net.JoinHostPort("127.0.0.1", p))
				}
			}
			return dialer.DialContext(dialCtx, network, addr)
		},
	}
	return &http.Client{
		Transport: &hostScopedTransport{
			isProd: isProd,
			strict: strictTr,
			local:  localTr,
		},
		Timeout: timeout,
	}
}

// SignedUploadURL calls `POST /api/v1/blobs/uploads` with an Idempotency-Key
// and returns the cloud's signed PUT URL or `Exists: true` when deduplicated.
func (c *HTTPSignedURLClient) SignedUploadURL(ctx context.Context, req ports.SignedUploadRequest) (ports.SignedURL, error) {
	if _, err := ports.RequireAccount(ctx); err != nil {
		return ports.SignedURL{}, err
	}
	sha := strings.ToLower(strings.TrimSpace(req.SHA256))
	if !ports.IsValidSHA256(sha) {
		return ports.SignedURL{}, fmt.Errorf("%w: invalid sha256", ports.ErrInvalidInput)
	}
	body, err := json.Marshal(struct {
		SHA256      string `json:"sha256"`
		Size        int64  `json:"size"`
		ContentType string `json:"content_type,omitempty"`
	}{
		SHA256:      sha,
		Size:        req.Size,
		ContentType: req.ContentType,
	})
	if err != nil {
		return ports.SignedURL{}, fmt.Errorf("sync/outbox: marshal upload request: %w", err)
	}

	endpoint := c.baseURL + "/api/v1/blobs/uploads"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return ports.SignedURL{}, fmt.Errorf("sync/outbox: build upload URL request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Idempotency-Key", "blob-upload:"+sha)
	if c.credential != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.credential)
	}

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return ports.SignedURL{}, fmt.Errorf("sync/outbox: request signed upload URL: %w", sanitizeCredentialErr(err, c.credential))
	}
	defer func() { _ = resp.Body.Close() }()

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, maxSignedURLResponseBytes))
	if err != nil {
		return ports.SignedURL{}, fmt.Errorf("sync/outbox: read signed upload URL response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ports.SignedURL{}, fmt.Errorf("sync/outbox: signed upload URL endpoint returned HTTP %d", resp.StatusCode)
	}

	var payload struct {
		Exists    bool              `json:"exists"`
		URL       string            `json:"url"`
		UploadURL string            `json:"upload_url"`
		Method    string            `json:"method"`
		Headers   map[string]string `json:"headers"`
		ExpiresAt *time.Time        `json:"expires_at"`
	}
	if err := json.Unmarshal(rawResp, &payload); err != nil {
		return ports.SignedURL{}, fmt.Errorf("sync/outbox: decode signed upload URL response: %w", err)
	}
	out := ports.SignedURL{
		Exists:  payload.Exists,
		URL:     firstNonEmpty(payload.UploadURL, payload.URL),
		Method:  payload.Method,
		Headers: payload.Headers,
	}
	if payload.ExpiresAt != nil {
		out.ExpiresAt = payload.ExpiresAt.UTC()
	}
	return out, nil
}

func sanitizeURLHost(err error, u *url.URL) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if u != nil && u.RawQuery != "" {
		msg = strings.ReplaceAll(msg, u.RawQuery, "[REDACTED]")
	}
	msg = telemetry.ScrubString(msg, false)
	return errors.New(msg)
}

func sanitizeCredentialErr(err error, credential string) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if credential != "" {
		msg = strings.ReplaceAll(msg, credential, "[REDACTED]")
	}
	msg = telemetry.ScrubString(msg, false)
	return errors.New(msg)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

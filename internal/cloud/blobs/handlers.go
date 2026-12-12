// Package blobs implements HUGO's cloud blob upload, SHA-256 deduplication,
// finalize digest verification, signed GET download redirect/metadata,
// CR-009 storage tiering metadata, and CR-012 storage usage metering handlers
// for `POST /api/v1/blobs/uploads` (`createBlobUpload`) and
// `GET /api/v1/blobs/{sha}` (`getBlob`).
package blobs

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/billing/meter"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/blobs/gcs"
	"github.com/hugo-ai/hugo/internal/httpx"
	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log event name for SYNC-BLOBS.
	LogEvent = "tun.sync_blobs"

	// DefaultBlobsBucket is the default GCS bucket name when BLOBS_BUCKET is unset.
	DefaultBlobsBucket = "blobs"

	// SKUStorageUpload is the CR-012 price_list SKU for GCS standard storage uploads.
	SKUStorageUpload = "storage:gcs:standard"

	// SKUStorageEgress is the CR-012 price_list SKU for GCS signed GET egress.
	SKUStorageEgress = "storage:gcs:egress"

	maxContentTypeLen            = 255
	ulidLen                      = 26
	maxIdempotencyTTL            = 10 * time.Minute
	defaultMaxIdempotencyEntries = 4096
	maxTrackedStagingKeys        = 4096
	maxTrackedUploadsPerKey      = 16
)

// StorageObjectTierStore is the narrow CR-009 repository subset used by blobs
// handlers to persist and refresh `storage_object_tiers` rows.
// Satisfied by *prodcap.StorageObjectTierRepo.
type StorageObjectTierStore interface {
	List(ctx context.Context, opts ports.ListOpts) (ports.Page[prodcap.StorageObjectTier], error)
	Put(ctx context.Context, v prodcap.StorageObjectTier) error
}

// stagedBlobStore is optionally implemented by object storage adapters (such as
// *gcs.Store) that isolate unverified client PUT uploads under per-upload
// staging keys and atomically promote digest-verified objects to canonical keys.
type stagedBlobStore interface {
	SignStagedUploadURL(ctx context.Context, uploadID string, req ports.SignedUploadRequest) (ports.SignedURL, error)
	GetStaged(ctx context.Context, uploadID, sha256 string) (io.ReadCloser, ports.BlobInfo, error)
	PromoteStaged(ctx context.Context, uploadID, sha256, contentType string) (ports.BlobInfo, error)
	DeleteStaged(ctx context.Context, uploadID, sha256 string) error
	ListStagedUploadIDs(ctx context.Context, sha256 string) ([]string, error)
}

// uploadURLSigner is optionally implemented by object storage adapters (such as
// *gcs.Store) that can issue a fresh signed PUT URL without short-circuiting on
// unfinalized object bytes.
type uploadURLSigner interface {
	SignUploadURL(ctx context.Context, req ports.SignedUploadRequest) (ports.SignedURL, error)
}

// downloadURLSigner is implemented by object storage adapters (such as
// *gcs.Store) that issue short-lived signed GET URLs for direct blob downloads.
type downloadURLSigner interface {
	SignedDownloadURL(ctx context.Context, sha256 string, ttl time.Duration) (ports.SignedURL, error)
}

// objectDeleter is optionally implemented by object storage adapters to purge
// corrupt uploads whose SHA-256 digest fails verification on finalize.
type objectDeleter interface {
	Delete(ctx context.Context, sha256 string) error
}

// blobMetaPutIfAbsent is optionally implemented by metadata stores (such as
// *devices.BlobMetaRepo) to insert atomically without overwriting existing rows.
type blobMetaPutIfAbsent interface {
	PutIfAbsent(ctx context.Context, item devices.Blob) (bool, error)
}

// Config configures a blobs HTTP Handler.
type Config struct {
	// Blobs is the content-addressed object storage port (required).
	Blobs ports.Blobs

	// Meta is the tenant-scoped relational metadata repository for `blobs` (required).
	Meta ports.BlobMetaRepo[devices.Blob]

	// Tiers optionally tracks CR-009 storage_object_tiers metadata per device/blob.
	Tiers StorageObjectTierStore

	// TierTx optionally wraps tier read-modify-write sequences in a DB transaction.
	TierTx ports.Tx

	// Meter optionally records CR-012 storage upload and egress usage rows plus
	// `hugo.usage.storage_bytes` OTel counters.
	Meter ports.UsageMeter

	// IdempotencyRepo optionally stores Idempotency-Key replay records for
	// `POST /api/v1/blobs/uploads`. When nil, a bounded in-memory tenant-scoped
	// store with expiration eviction is used.
	IdempotencyRepo ports.Repo[httpx.IdempotencyRecord]

	// IdempotencyTTL optionally bounds Idempotency-Key replay TTL. Always clamped
	// strictly below signed upload/download URL expiry so expired signed URLs are
	// never replayed.
	IdempotencyTTL time.Duration

	// IdempotencyMaxEntries bounds the fallback in-memory idempotency store size.
	// Defaults to 4096.
	IdempotencyMaxEntries int

	// DownloadSigner optionally overrides signed GET URL issuance when Blobs
	// does not itself implement SignedDownloadURL (for example in unit tests
	// using fakes.MemoryBlobs).
	DownloadSigner func(ctx context.Context, accountID, sha256 string, ttl time.Duration) (ports.SignedURL, error)

	// Clock supplies deterministic UTC time. Defaults to ports.RealClock{}.
	Clock ports.Clock

	// Logger receives structured `tun.sync_blobs` logs (never signed URLs, tokens, or emails).
	Logger *slog.Logger

	// UploadTTL overrides ports.DefaultSignedURLTTL (15m) when positive.
	UploadTTL time.Duration

	// DownloadTTL overrides gcs.DefaultDownloadTTL (5m) when positive.
	DownloadTTL time.Duration

	// MaxUploadBytes overrides gcs.DefaultMaxUploadBytes (512 MiB) when positive.
	MaxUploadBytes int64
}

// Handler serves `POST /api/v1/blobs/uploads` (`CreateBlobUpload`) and
// `GET /api/v1/blobs/{sha}` (`GetBlob`) using generated `api/gen` types.
type Handler struct {
	blobs          ports.Blobs
	meta           ports.BlobMetaRepo[devices.Blob]
	tiers          StorageObjectTierStore
	tierTx         ports.Tx
	tierMu         sync.Mutex
	meter          ports.UsageMeter
	idempotency    *httpx.IdempotencyMiddleware
	staging        *stagingTracker
	downloadSigner func(ctx context.Context, accountID, sha256 string, ttl time.Duration) (ports.SignedURL, error)
	clock          ports.Clock
	logger         *slog.Logger
	uploadTTL      time.Duration
	downloadTTL    time.Duration
	maxUploadBytes int64
}

// NewHandler constructs a Handler from cfg.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.Blobs == nil {
		return nil, fmt.Errorf("%w: blobs storage port is required", ports.ErrInvalidInput)
	}
	if cfg.Meta == nil {
		return nil, fmt.Errorf("%w: blob metadata repository is required", ports.ErrInvalidInput)
	}

	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	uploadTTL := cfg.UploadTTL
	if uploadTTL <= 0 {
		uploadTTL = ports.DefaultSignedURLTTL
	}
	downloadTTL := cfg.DownloadTTL
	if downloadTTL <= 0 {
		downloadTTL = gcs.DefaultDownloadTTL
	}
	maxUpload := cfg.MaxUploadBytes
	if maxUpload <= 0 {
		maxUpload = gcs.DefaultMaxUploadBytes
	}

	idemRepo := cfg.IdempotencyRepo
	if idemRepo == nil {
		maxEntries := cfg.IdempotencyMaxEntries
		if maxEntries <= 0 {
			maxEntries = defaultMaxIdempotencyEntries
		}
		idemRepo = newMemoryIdempotencyRepo(clk, maxEntries)
	}
	idemTTL := computeIdempotencyTTL(cfg.IdempotencyTTL, uploadTTL, downloadTTL)
	idemMW := httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
		Repo:  &nonTransientIdempotencyRepo{inner: idemRepo},
		Clock: clk,
		TTL:   idemTTL,
	})

	return &Handler{
		blobs:          cfg.Blobs,
		meta:           cfg.Meta,
		tiers:          cfg.Tiers,
		tierTx:         cfg.TierTx,
		meter:          cfg.Meter,
		idempotency:    idemMW,
		staging:        newStagingTracker(clk),
		downloadSigner: cfg.DownloadSigner,
		clock:          clk,
		logger:         logger,
		uploadTTL:      uploadTTL,
		downloadTTL:    downloadTTL,
		maxUploadBytes: maxUpload,
	}, nil
}

func computeIdempotencyTTL(requested, uploadTTL, downloadTTL time.Duration) time.Duration {
	minURLTTL := uploadTTL
	if downloadTTL > 0 && (minURLTTL <= 0 || downloadTTL < minURLTTL) {
		minURLTTL = downloadTTL
	}
	if minURLTTL <= 0 {
		minURLTTL = gcs.DefaultDownloadTTL
	}

	// Keep idempotency replay strictly shorter than signed URL validity so a
	// cached response never replays an already-expired upload or download URL.
	var maxSafe time.Duration
	switch {
	case minURLTTL > 2*time.Minute:
		maxSafe = minURLTTL - time.Minute
	default:
		maxSafe = minURLTTL / 2
		if maxSafe <= 0 {
			maxSafe = time.Millisecond
		}
	}
	if maxSafe > maxIdempotencyTTL {
		maxSafe = maxIdempotencyTTL
	}
	if requested > 0 && requested < maxSafe {
		return requested
	}
	return maxSafe
}

// CreateBlobUpload handles `POST /api/v1/blobs/uploads` (`operationId: createBlobUpload`).
//
// When `finalize` is omitted or false, checks whether `sha256` already exists
// for the caller's tenant and either returns `{exists: true}` with no URL
// issued (dedupe) or issues a short-lived pre-signed PUT URL.
//
// When `finalize` is true, streams the uploaded object from storage, verifies
// its SHA-256 digest (rejecting mismatches with 422 and removing the corrupt
// object), persists `blobs` metadata, marks CR-009 `cloud_synced=true`, and
// emits idempotent CR-012 storage upload metering.
func (h *Handler) CreateBlobUpload(w http.ResponseWriter, r *http.Request, params gen.CreateBlobUploadParams) {
	ctx, acct, ok := resolveTenantContext(r)
	if !ok {
		httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, authzenforcer.ErrUnauthenticated)
		return
	}

	rWithTenant := r.WithContext(ctx)
	if h.idempotency != nil && rWithTenant.Header.Get(httpx.HeaderIdempotencyKey) != "" {
		rawKey := rWithTenant.Header.Get(httpx.HeaderIdempotencyKey)
		if !isValidIdempotencyKey(rawKey) {
			httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, httpx.Problem{
				Status:  http.StatusBadRequest,
				Code:    httpx.CodeInvalidRequest,
				Detail:  "Idempotency-Key must be 1 to 128 printable ASCII characters",
				Pointer: "/header/Idempotency-Key",
			})
			return
		}
		// Scope Idempotency-Key by authenticated caller principal (after Casbin
		// authz) so distinct users/keys inside the same tenant never replay or
		// collide on each other's responses or in-flight uploads.
		rScoped := rWithTenant.Clone(ctx)
		rScoped.Header.Set(httpx.HeaderIdempotencyKey, scopeIdempotencyKey(ctx, strings.TrimSpace(rawKey)))
		h.idempotency.Middleware(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			h.serveCreateBlobUpload(w, req, req.Context(), acct, params)
		})).ServeHTTP(w, rScoped)
		return
	}
	h.serveCreateBlobUpload(w, rWithTenant, ctx, acct, params)
}

func (h *Handler) serveCreateBlobUpload(w http.ResponseWriter, r *http.Request, ctx context.Context, acct string, params gen.CreateBlobUploadParams) {
	if params.IdempotencyKey != nil {
		if !isValidIdempotencyKey(*params.IdempotencyKey) {
			httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, httpx.Problem{
				Status:  http.StatusBadRequest,
				Code:    httpx.CodeInvalidRequest,
				Detail:  "Idempotency-Key must be 1 to 128 printable ASCII characters",
				Pointer: "/header/Idempotency-Key",
			})
			return
		}
	}

	var req gen.CreateBlobUploadJSONRequestBody
	if err := decodeStrictJSON(r.Body, &req); err != nil {
		if httpx.IsBodyTooLarge(err) {
			httpx.FromError(w, r, err)
			return
		}
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("invalid JSON request body"))
		return
	}

	parsed, fieldErr := h.validateUploadRequest(req)
	if fieldErr != nil {
		httpx.FromError(w, r, fieldErr)
		return
	}

	if parsed.finalize {
		h.handleFinalizeUpload(w, r, ctx, acct, parsed)
		return
	}
	h.handleInitiateUpload(w, r, ctx, acct, parsed)
}

type validatedUpload struct {
	sha256      string
	uploadID    string
	size        int64
	hasSize     bool
	contentType string
	finalize    bool
	tier        gen.StorageTier
	hasTier     bool
	category    gen.StorageCategory
	hasCategory bool
	pinned      bool
	hasPinned   bool
	deviceID    string
	botID       string
	runID       string
}

func (h *Handler) validateUploadRequest(req gen.CreateBlobUploadJSONRequestBody) (validatedUpload, error) {
	var out validatedUpload
	if req == nil {
		return out, &httpx.FieldError{
			Field:   "/sha256",
			Message: "sha256 must be a 64-character lowercase hex digest",
		}
	}

	rawSHA, hasSHA, err := optStringField(req, "sha256")
	if err != nil || !hasSHA || !ports.IsValidSHA256(rawSHA) {
		return out, &httpx.FieldError{
			Field:   "/sha256",
			Message: "sha256 must be a 64-character lowercase hex digest",
		}
	}
	out.sha256 = rawSHA

	if rawUID, hasUID, err := optStringField(req, "upload_id"); err != nil {
		return out, &httpx.FieldError{Field: "/upload_id", Message: "upload_id must be an 8 to 64 character token"}
	} else if hasUID && strings.TrimSpace(rawUID) != "" {
		uid := strings.TrimSpace(rawUID)
		if !isValidUploadID(uid) {
			return out, &httpx.FieldError{Field: "/upload_id", Message: "upload_id must be an 8 to 64 character alphanumeric/hyphen/underscore token"}
		}
		out.uploadID = uid
	}

	if fin, hasFin, err := optBoolField(req, "finalize"); err != nil {
		return out, &httpx.FieldError{Field: "/finalize", Message: "finalize must be a boolean"}
	} else if hasFin {
		out.finalize = fin
	}

	if sz, hasSize, err := optInt64Field(req, "size"); err != nil {
		return out, &httpx.FieldError{Field: "/size", Message: "size must be an integer >= 0"}
	} else if hasSize {
		if sz < 0 {
			return out, &httpx.FieldError{Field: "/size", Message: "size must be >= 0"}
		}
		if sz > h.maxUploadBytes {
			return out, httpx.Problem{
				Status:  http.StatusRequestEntityTooLarge,
				Code:    httpx.CodePayloadTooLarge,
				Detail:  "blob size exceeds maximum allowed upload size",
				Pointer: "/size",
			}
		}
		out.size = sz
		out.hasSize = true
	}

	ct := gcs.DefaultContentType
	if rawCT, hasCT, err := optStringField(req, "content_type"); err != nil {
		return out, &httpx.FieldError{Field: "/content_type", Message: "content_type must be a string"}
	} else if hasCT && strings.TrimSpace(rawCT) != "" {
		trimmed := strings.TrimSpace(rawCT)
		if len(trimmed) > maxContentTypeLen || strings.ContainsAny(trimmed, "\r\n") {
			return out, &httpx.FieldError{
				Field:   "/content_type",
				Message: "content_type must be a valid MIME type without control characters",
			}
		}
		ct = trimmed
	}
	out.contentType = ct

	// CR-009: track explicit field presence so omitted fields preserve existing
	// storage_object_tiers values on finalize and deduped uploads while brand-new
	// rows still default to `cloud` / `artifacts` / `pinned=false`.
	if rawTier, hasTier, err := optStringField(req, "storage_tier"); err != nil {
		return out, &httpx.FieldError{Field: "/storage_tier", Message: "storage_tier must be one of cloud, host, local_cache"}
	} else if hasTier && strings.TrimSpace(rawTier) != "" {
		t := gen.StorageTier(strings.TrimSpace(rawTier))
		if !t.Valid() {
			return out, &httpx.FieldError{
				Field:   "/storage_tier",
				Message: "storage_tier must be one of cloud, host, local_cache",
			}
		}
		out.tier = t
		out.hasTier = true
	}

	if rawCat, hasCat, err := optStringField(req, "category"); err != nil {
		return out, &httpx.FieldError{Field: "/category", Message: "category must be one of artifacts, recordings, browser_cache, skill_venvs, offline_db, logs_temp"}
	} else if hasCat && strings.TrimSpace(rawCat) != "" {
		c := gen.StorageCategory(strings.TrimSpace(rawCat))
		if !c.Valid() {
			return out, &httpx.FieldError{
				Field:   "/category",
				Message: "category must be one of artifacts, recordings, browser_cache, skill_venvs, offline_db, logs_temp",
			}
		}
		out.category = c
		out.hasCategory = true
	}

	if pinned, hasPinned, err := optBoolField(req, "pinned"); err != nil {
		return out, &httpx.FieldError{Field: "/pinned", Message: "pinned must be a boolean"}
	} else if hasPinned {
		out.pinned = pinned
		out.hasPinned = true
	}

	if rawDev, hasDev, err := optStringField(req, "device_id"); err != nil {
		return out, &httpx.FieldError{Field: "/device_id", Message: "device_id must be a 26-character ULID"}
	} else if hasDev && strings.TrimSpace(rawDev) != "" {
		devID := strings.TrimSpace(rawDev)
		if !isValidULIDToken(devID) {
			return out, &httpx.FieldError{
				Field:   "/device_id",
				Message: "device_id must be a 26-character ULID",
			}
		}
		out.deviceID = devID
	}

	if rawBot, hasBot, err := optStringField(req, "bot_id"); err != nil {
		return out, &httpx.FieldError{Field: "/bot_id", Message: "bot_id must be a 26-character ULID"}
	} else if hasBot && strings.TrimSpace(rawBot) != "" {
		botID := strings.TrimSpace(rawBot)
		if !isValidULIDToken(botID) {
			return out, &httpx.FieldError{
				Field:   "/bot_id",
				Message: "bot_id must be a 26-character ULID",
			}
		}
		out.botID = botID
	}

	if rawRun, hasRun, err := optStringField(req, "run_id"); err != nil {
		return out, &httpx.FieldError{Field: "/run_id", Message: "run_id must be a 26-character ULID"}
	} else if hasRun && strings.TrimSpace(rawRun) != "" {
		runID := strings.TrimSpace(rawRun)
		if !isValidULIDToken(runID) {
			return out, &httpx.FieldError{
				Field:   "/run_id",
				Message: "run_id must be a 26-character ULID",
			}
		}
		out.runID = runID
	}

	return out, nil
}

func optStringField(m map[string]any, key string) (string, bool, error) {
	v, ok := m[key]
	if !ok || v == nil {
		return "", false, nil
	}
	s, ok := v.(string)
	if !ok {
		return "", true, errors.New("expected string")
	}
	return s, true, nil
}

func optBoolField(m map[string]any, key string) (bool, bool, error) {
	v, ok := m[key]
	if !ok || v == nil {
		return false, false, nil
	}
	b, ok := v.(bool)
	if !ok {
		return false, true, errors.New("expected bool")
	}
	return b, true, nil
}

func optInt64Field(m map[string]any, key string) (int64, bool, error) {
	v, ok := m[key]
	if !ok || v == nil {
		return 0, false, nil
	}
	switch n := v.(type) {
	case json.Number:
		i, err := n.Int64()
		return i, true, err
	case float64:
		if n != float64(int64(n)) {
			return 0, true, errors.New("expected integer")
		}
		return int64(n), true, nil
	case int64:
		return n, true, nil
	case int:
		return int64(n), true, nil
	default:
		return 0, true, errors.New("expected integer")
	}
}

func (h *Handler) handleInitiateUpload(
	w http.ResponseWriter,
	r *http.Request,
	ctx context.Context,
	acct string,
	in validatedUpload,
) {
	now := h.clock.Now().UTC()

	// 1. Check authoritative tenant-scoped metadata for SHA-256 deduplication.
	existing, err := h.meta.Get(ctx, in.sha256)
	if err == nil {
		tier, category, pinned := h.upsertTierMetadata(ctx, tierPatch{
			deviceID:    in.deviceID,
			sha:         existing.SHA256,
			tier:        in.tier,
			hasTier:     in.hasTier,
			category:    in.category,
			hasCategory: in.hasCategory,
			pinned:      in.pinned,
			hasPinned:   in.hasPinned,
			sizeBytes:   existing.Size,
			cloudSynced: true,
			now:         now,
		})

		// AC-1: existing blob returns `exists: true` and NO URL is issued.
		resp := gen.Blob{
			Sha256:         existing.SHA256,
			Size:           existing.Size,
			ContentType:    blobContentType(existing.ContentType),
			CreatedAt:      existing.CreatedAt.UTC(),
			Exists:         true,
			StorageTier:    &tier,
			Category:       &category,
			Pinned:         &pinned,
			CloudSynced:    boolPtr(true),
			LastAccessedAt: &now,
		}
		if in.deviceID != "" {
			dev := in.deviceID
			resp.DeviceId = &dev
		}

		h.logOutcome(ctx, slog.LevelInfo, acct, in.botID, in.runID, "dedupe_hit")
		w.Header().Set("Cache-Control", "no-store")
		_ = httpx.WriteJSON(w, http.StatusOK, resp)
		return
	}
	if !errors.Is(err, ports.ErrNotFound) {
		h.logOutcome(ctx, slog.LevelError, acct, in.botID, in.runID, "meta_lookup_failed")
		httpx.FromError(w, r, err)
		return
	}

	// 2. Blob does not exist yet for this account: issue a short-lived signed PUT URL
	// targeting an isolated per-upload staging object when supported so previously
	// issued upload URLs can never overwrite or race with a finalized canonical blob.
	signed, err := h.issueUploadURL(ctx, acct, ports.SignedUploadRequest{
		SHA256:      in.sha256,
		Size:        in.size,
		ContentType: in.contentType,
		TTL:         h.uploadTTL,
	})
	if err != nil {
		h.logOutcome(ctx, slog.LevelError, acct, in.botID, in.runID, "sign_upload_failed")
		httpx.FromError(w, r, err)
		return
	}

	tier, category, pinned := h.upsertTierMetadata(ctx, tierPatch{
		deviceID:    in.deviceID,
		sha:         in.sha256,
		tier:        in.tier,
		hasTier:     in.hasTier,
		category:    in.category,
		hasCategory: in.hasCategory,
		pinned:      in.pinned,
		hasPinned:   in.hasPinned,
		sizeBytes:   in.size,
		cloudSynced: false,
		now:         now,
	})

	resp := gen.Blob{
		Sha256:         in.sha256,
		Size:           in.size,
		ContentType:    in.contentType,
		CreatedAt:      now,
		Exists:         false,
		StorageTier:    &tier,
		Category:       &category,
		Pinned:         &pinned,
		CloudSynced:    boolPtr(false),
		LastAccessedAt: &now,
	}
	if in.deviceID != "" {
		dev := in.deviceID
		resp.DeviceId = &dev
	}
	if signed.URL != "" {
		u := signed.URL
		resp.UploadUrl = &u
	}
	if signed.Method != "" {
		m := signed.Method
		resp.UploadMethod = &m
	}
	if len(signed.Headers) > 0 {
		hdrs := make(map[string]string, len(signed.Headers))
		for k, v := range signed.Headers {
			hdrs[k] = v
		}
		resp.UploadHeaders = &hdrs
	}
	if !signed.ExpiresAt.IsZero() {
		exp := signed.ExpiresAt.UTC()
		resp.UploadExpiresAt = &exp
	}

	h.logOutcome(ctx, slog.LevelInfo, acct, in.botID, in.runID, "upload_url_issued")
	w.Header().Set("Cache-Control", "no-store")
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

func (h *Handler) handleFinalizeUpload(
	w http.ResponseWriter,
	r *http.Request,
	ctx context.Context,
	acct string,
	in validatedUpload,
) {
	now := h.clock.Now().UTC()

	// 1. Idempotent fast path if already finalized for this tenant.
	existing, err := h.meta.Get(ctx, in.sha256)
	if err == nil {
		h.writeIdempotentFinalized(w, ctx, acct, in, existing, now)
		return
	}
	if !errors.Is(err, ports.ErrNotFound) {
		h.logOutcome(ctx, slog.LevelError, acct, in.botID, in.runID, "meta_lookup_failed")
		httpx.FromError(w, r, err)
		return
	}

	// 2. When object storage supports isolated staging keys (GCS), stream and
	// verify staged object(s), atomically promote to canonical
	// `accounts/<account_id>/blobs/<sha256>` with `ifGenerationMatch=0`, and
	// delete ONLY staging objects — never overwriting or deleting canonical blobs.
	if staged, ok := h.blobs.(stagedBlobStore); ok {
		h.handleFinalizeStaged(w, r, ctx, acct, in, staged, now)
		return
	}

	// Fallback path for minimal ports.Blobs fakes without staged upload support.
	rc, info, err := h.blobs.Get(ctx, in.sha256)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.logOutcome(ctx, slog.LevelWarn, acct, in.botID, in.runID, "finalize_object_missing")
			httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("uploaded blob object not found in storage"))
			return
		}
		h.logOutcome(ctx, slog.LevelError, acct, in.botID, in.runID, "finalize_read_failed")
		httpx.FromError(w, r, err)
		return
	}

	hasher := sha256.New()
	actualSize, copyErr := io.Copy(hasher, io.LimitReader(rc, h.maxUploadBytes+1))
	_ = rc.Close()
	if copyErr != nil {
		h.logOutcome(ctx, slog.LevelError, acct, in.botID, in.runID, "finalize_stream_failed")
		httpx.FromError(w, r, fmt.Errorf("%w: failed reading uploaded object", ports.ErrUpstreamUnavailable))
		return
	}
	if actualSize > h.maxUploadBytes {
		h.purgeUnverifiedObjectIfUnfinalized(ctx, in.sha256)
		h.logOutcome(ctx, slog.LevelWarn, acct, in.botID, in.runID, "finalize_payload_too_large")
		httpx.ErrorContext(w, ctx, http.StatusRequestEntityTooLarge, httpx.CodePayloadTooLarge, errors.New("uploaded blob exceeds maximum allowed size"))
		return
	}

	actualSHA := hex.EncodeToString(hasher.Sum(nil))
	if actualSHA != in.sha256 {
		h.purgeUnverifiedObjectIfUnfinalized(ctx, in.sha256)
		h.logOutcome(ctx, slog.LevelWarn, acct, in.botID, in.runID, "hash_mismatch")
		httpx.FromError(w, r, &httpx.FieldError{
			Field:   "/sha256",
			Message: ports.ErrDigestMismatch.Error(),
		})
		return
	}

	if in.hasSize && in.size != actualSize {
		h.logOutcome(ctx, slog.LevelWarn, acct, in.botID, in.runID, "size_mismatch")
		httpx.FromError(w, r, &httpx.FieldError{
			Field:   "/size",
			Message: "declared size does not match uploaded object size",
		})
		return
	}

	h.commitFinalizedBlob(w, r, ctx, acct, in, actualSize, info, now)
}

func (h *Handler) handleFinalizeStaged(
	w http.ResponseWriter,
	r *http.Request,
	ctx context.Context,
	acct string,
	in validatedUpload,
	staged stagedBlobStore,
	now time.Time,
) {
	candidates, listErr := h.collectStagedCandidates(ctx, acct, in, staged)
	if len(candidates) == 0 {
		if listErr != nil {
			h.logOutcome(ctx, slog.LevelError, acct, in.botID, in.runID, "finalize_list_staged_failed")
			writeFinalizeListError(w, r, ctx, listErr)
			return
		}
		h.logOutcome(ctx, slog.LevelWarn, acct, in.botID, in.runID, "finalize_object_missing")
		httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("uploaded blob object not found in storage"))
		return
	}

	var (
		sawTooLarge     bool
		sawHashMismatch bool
		sawSizeMismatch bool
	)

	for _, uid := range candidates {
		rc, info, err := staged.GetStaged(ctx, uid, in.sha256)
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				h.staging.remove(acct, in.sha256, uid)
				continue
			}
			h.logOutcome(ctx, slog.LevelError, acct, in.botID, in.runID, "finalize_read_failed")
			httpx.FromError(w, r, err)
			return
		}

		hasher := sha256.New()
		actualSize, copyErr := io.Copy(hasher, io.LimitReader(rc, h.maxUploadBytes+1))
		_ = rc.Close()
		if copyErr != nil {
			h.logOutcome(ctx, slog.LevelError, acct, in.botID, in.runID, "finalize_stream_failed")
			httpx.FromError(w, r, fmt.Errorf("%w: failed reading uploaded object", ports.ErrUpstreamUnavailable))
			return
		}

		if actualSize > h.maxUploadBytes {
			h.deleteStagedObject(ctx, staged, uid, in.sha256)
			h.staging.remove(acct, in.sha256, uid)
			sawTooLarge = true
			continue
		}

		actualSHA := hex.EncodeToString(hasher.Sum(nil))
		if actualSHA != in.sha256 {
			h.deleteStagedObject(ctx, staged, uid, in.sha256)
			h.staging.remove(acct, in.sha256, uid)
			sawHashMismatch = true
			continue
		}

		if in.hasSize && in.size != actualSize {
			sawSizeMismatch = true
			continue
		}

		finalCT := in.contentType
		if finalCT == gcs.DefaultContentType && strings.TrimSpace(info.ContentType) != "" {
			finalCT = strings.TrimSpace(info.ContentType)
		}

		promotedInfo, promoteErr := staged.PromoteStaged(ctx, uid, in.sha256, finalCT)
		if promoteErr != nil {
			if errors.Is(promoteErr, ports.ErrNotFound) {
				h.staging.remove(acct, in.sha256, uid)
				continue
			}
			h.logOutcome(ctx, slog.LevelError, acct, in.botID, in.runID, "finalize_promote_failed")
			httpx.FromError(w, r, promoteErr)
			return
		}

		if promotedInfo.ContentType == "" {
			promotedInfo.ContentType = finalCT
		}
		if promotedInfo.CreatedAt.IsZero() {
			promotedInfo.CreatedAt = info.CreatedAt
		}
		if h.commitFinalizedBlob(w, r, ctx, acct, in, actualSize, promotedInfo, now) {
			// Delete ONLY the staging object after canonical promotion AND metadata commit succeed.
			h.deleteStagedObject(ctx, staged, uid, in.sha256)
			h.staging.remove(acct, in.sha256, uid)
		}
		return
	}

	// Re-check authoritative metadata in case a concurrent request finalized the
	// blob while we were scanning candidates.
	if existing, err := h.meta.Get(ctx, in.sha256); err == nil {
		h.writeIdempotentFinalized(w, ctx, acct, in, existing, now)
		return
	}

	switch {
	case sawTooLarge:
		h.logOutcome(ctx, slog.LevelWarn, acct, in.botID, in.runID, "finalize_payload_too_large")
		httpx.ErrorContext(w, ctx, http.StatusRequestEntityTooLarge, httpx.CodePayloadTooLarge, errors.New("uploaded blob exceeds maximum allowed size"))
	case sawHashMismatch:
		h.logOutcome(ctx, slog.LevelWarn, acct, in.botID, in.runID, "hash_mismatch")
		httpx.FromError(w, r, &httpx.FieldError{
			Field:   "/sha256",
			Message: ports.ErrDigestMismatch.Error(),
		})
	case sawSizeMismatch:
		h.logOutcome(ctx, slog.LevelWarn, acct, in.botID, in.runID, "size_mismatch")
		httpx.FromError(w, r, &httpx.FieldError{
			Field:   "/size",
			Message: "declared size does not match uploaded object size",
		})
	case listErr != nil:
		h.logOutcome(ctx, slog.LevelError, acct, in.botID, in.runID, "finalize_list_staged_failed")
		writeFinalizeListError(w, r, ctx, listErr)
	default:
		h.logOutcome(ctx, slog.LevelWarn, acct, in.botID, in.runID, "finalize_object_missing")
		httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("uploaded blob object not found in storage"))
	}
}

func writeFinalizeListError(w http.ResponseWriter, r *http.Request, ctx context.Context, err error) {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		httpx.FromError(w, r, err)
		return
	}
	httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("staged blob lookup temporarily unavailable"))
}

func (h *Handler) collectStagedCandidates(ctx context.Context, acct string, in validatedUpload, staged stagedBlobStore) ([]string, error) {
	if in.uploadID != "" {
		return []string{in.uploadID}, nil
	}
	seen := make(map[string]struct{})
	out := make([]string, 0, 4)
	for _, uid := range h.staging.list(acct, in.sha256) {
		if _, dup := seen[uid]; !dup {
			seen[uid] = struct{}{}
			out = append(out, uid)
		}
	}
	remoteIDs, listErr := staged.ListStagedUploadIDs(ctx, in.sha256)
	if listErr == nil {
		for _, uid := range remoteIDs {
			if _, dup := seen[uid]; !dup {
				seen[uid] = struct{}{}
				out = append(out, uid)
			}
		}
	}
	return out, listErr
}

func (h *Handler) writeIdempotentFinalized(
	w http.ResponseWriter,
	ctx context.Context,
	acct string,
	in validatedUpload,
	existing devices.Blob,
	now time.Time,
) {
	tier, category, pinned := h.upsertTierMetadata(ctx, tierPatch{
		deviceID:    in.deviceID,
		sha:         existing.SHA256,
		tier:        in.tier,
		hasTier:     in.hasTier,
		category:    in.category,
		hasCategory: in.hasCategory,
		pinned:      in.pinned,
		hasPinned:   in.hasPinned,
		sizeBytes:   existing.Size,
		cloudSynced: true,
		now:         now,
	})
	h.recordStorageUsage(ctx, acct, in.botID, in.runID, existing.SHA256, existing.Size, "upload", now)

	resp := gen.Blob{
		Sha256:         existing.SHA256,
		Size:           existing.Size,
		ContentType:    blobContentType(existing.ContentType),
		CreatedAt:      existing.CreatedAt.UTC(),
		Exists:         true,
		StorageTier:    &tier,
		Category:       &category,
		Pinned:         &pinned,
		CloudSynced:    boolPtr(true),
		LastAccessedAt: &now,
	}
	if in.deviceID != "" {
		dev := in.deviceID
		resp.DeviceId = &dev
	}
	h.attachDownloadURL(ctx, acct, existing.SHA256, &resp)

	h.logOutcome(ctx, slog.LevelInfo, acct, in.botID, in.runID, "finalize_idempotent")
	w.Header().Set("Cache-Control", "no-store")
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

func (h *Handler) commitFinalizedBlob(
	w http.ResponseWriter,
	r *http.Request,
	ctx context.Context,
	acct string,
	in validatedUpload,
	actualSize int64,
	info ports.BlobInfo,
	now time.Time,
) bool {
	finalCT := in.contentType
	if finalCT == gcs.DefaultContentType && strings.TrimSpace(info.ContentType) != "" {
		finalCT = strings.TrimSpace(info.ContentType)
	}
	createdAt := now
	if !info.CreatedAt.IsZero() {
		createdAt = info.CreatedAt.UTC()
	}

	metaRow := devices.Blob{
		SHA256:      in.sha256,
		AccountID:   acct,
		Size:        actualSize,
		ContentType: strPtr(finalCT),
		CreatedAt:   createdAt,
	}
	if err := h.putBlobMeta(ctx, metaRow); err != nil {
		h.logOutcome(ctx, slog.LevelError, acct, in.botID, in.runID, "meta_persist_failed")
		httpx.FromError(w, r, err)
		return false
	}

	tier, category, pinned := h.upsertTierMetadata(ctx, tierPatch{
		deviceID:    in.deviceID,
		sha:         in.sha256,
		tier:        in.tier,
		hasTier:     in.hasTier,
		category:    in.category,
		hasCategory: in.hasCategory,
		pinned:      in.pinned,
		hasPinned:   in.hasPinned,
		sizeBytes:   actualSize,
		cloudSynced: true,
		now:         now,
	})
	h.recordStorageUsage(ctx, acct, in.botID, in.runID, in.sha256, actualSize, "upload", now)

	resp := gen.Blob{
		Sha256:         in.sha256,
		Size:           actualSize,
		ContentType:    finalCT,
		CreatedAt:      createdAt,
		Exists:         true,
		StorageTier:    &tier,
		Category:       &category,
		Pinned:         &pinned,
		CloudSynced:    boolPtr(true),
		LastAccessedAt: &now,
	}
	if in.deviceID != "" {
		dev := in.deviceID
		resp.DeviceId = &dev
	}
	h.attachDownloadURL(ctx, acct, in.sha256, &resp)

	h.logOutcome(ctx, slog.LevelInfo, acct, in.botID, in.runID, "finalized")
	w.Header().Set("Cache-Control", "no-store")
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
	return true
}

// GetBlob handles `GET /api/v1/blobs/{sha}` (`operationId: getBlob`).
//
// Strictly tenant-scoped: cross-tenant or unknown digests always return 404
// without leaking existence. By default (or `redirect=true`) responds with
// `302 Found` to a short-lived signed GET URL; when `redirect=false` or
// `Accept: application/json` is sent (without `redirect=true`), responds with
// `200 OK` JSON containing `download_url`, `download_expires_at`, and CR-009
// storage tier metadata. Emits idempotent CR-012 egress usage metering.
func (h *Handler) GetBlob(w http.ResponseWriter, r *http.Request, sha string, params gen.GetBlobParams) {
	ctx, acct, ok := resolveTenantContext(r)
	if !ok {
		httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, authzenforcer.ErrUnauthenticated)
		return
	}

	if !ports.IsValidSHA256(sha) {
		h.logOutcome(ctx, slog.LevelInfo, acct, "", "", "invalid_sha_not_found")
		httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("blob not found"))
		return
	}

	deviceID := ""
	if params.DeviceId != nil && strings.TrimSpace(*params.DeviceId) != "" {
		deviceID = strings.TrimSpace(*params.DeviceId)
		if !isValidULIDToken(deviceID) {
			httpx.FromError(w, r, &httpx.FieldError{
				Field:   "/query/device_id",
				Message: "device_id must be a 26-character ULID",
			})
			return
		}
	}

	blob, err := h.meta.Get(ctx, sha)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.logOutcome(ctx, slog.LevelInfo, acct, "", "", "not_found")
			httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("blob not found"))
			return
		}
		h.logOutcome(ctx, slog.LevelError, acct, "", "", "meta_lookup_failed")
		httpx.FromError(w, r, err)
		return
	}

	signed, err := h.issueDownloadURL(ctx, acct, sha)
	if err != nil {
		h.logOutcome(ctx, slog.LevelError, acct, "", "", "sign_download_failed")
		httpx.FromError(w, r, err)
		return
	}

	now := h.clock.Now().UTC()
	tier, category, pinned, resolvedDeviceID := h.touchTierOnRead(ctx, deviceID, sha, now)

	// CR-012: record idempotent signed GET egress metering.
	h.recordStorageUsage(ctx, acct, "", "", sha, blob.Size, "egress", now)

	if shouldReturnJSON(r, params.Redirect) {
		resp := gen.Blob{
			Sha256:         blob.SHA256,
			Size:           blob.Size,
			ContentType:    blobContentType(blob.ContentType),
			CreatedAt:      blob.CreatedAt.UTC(),
			Exists:         true,
			StorageTier:    &tier,
			Category:       &category,
			Pinned:         &pinned,
			CloudSynced:    boolPtr(true),
			LastAccessedAt: &now,
		}
		if resolvedDeviceID != "" {
			dev := resolvedDeviceID
			resp.DeviceId = &dev
		}
		if signed.URL != "" {
			u := signed.URL
			resp.DownloadUrl = &u
		}
		if !signed.ExpiresAt.IsZero() {
			exp := signed.ExpiresAt.UTC()
			resp.DownloadExpiresAt = &exp
		}

		h.logOutcome(ctx, slog.LevelInfo, acct, "", "", "download_url_json")
		w.Header().Set("Cache-Control", "no-store")
		_ = httpx.WriteJSON(w, http.StatusOK, resp)
		return
	}

	buildinfo.WriteHealthHeader(w)
	hdr := w.Header()
	hdr.Set("Location", signed.URL)
	hdr.Set("Cache-Control", "no-store")
	hdr.Set("X-Hugo-Storage-Tier", string(tier))
	hdr.Set("X-Hugo-Storage-Category", string(category))
	hdr.Set("X-Hugo-Storage-Pinned", strconv.FormatBool(pinned))
	hdr.Set("X-Hugo-Last-Accessed-At", now.Format(time.RFC3339))

	h.logOutcome(ctx, slog.LevelInfo, acct, "", "", "download_redirect")
	w.WriteHeader(http.StatusFound)
}

func (h *Handler) issueUploadURL(ctx context.Context, acct string, req ports.SignedUploadRequest) (ports.SignedURL, error) {
	if staged, ok := h.blobs.(stagedBlobStore); ok {
		uid, err := newUploadID()
		if err != nil {
			return ports.SignedURL{}, err
		}
		signed, err := staged.SignStagedUploadURL(ctx, uid, req)
		if err != nil {
			return ports.SignedURL{}, err
		}
		exp := signed.ExpiresAt
		if exp.IsZero() {
			exp = h.clock.Now().UTC().Add(h.uploadTTL)
		}
		h.staging.add(acct, req.SHA256, uid, exp)
		return signed, nil
	}
	if rawSigner, ok := h.blobs.(uploadURLSigner); ok {
		return rawSigner.SignUploadURL(ctx, req)
	}
	return h.blobs.SignedUploadURL(ctx, req)
}

func (h *Handler) issueDownloadURL(ctx context.Context, acct, sha string) (ports.SignedURL, error) {
	if ds, ok := h.blobs.(downloadURLSigner); ok {
		return ds.SignedDownloadURL(ctx, sha, h.downloadTTL)
	}
	if h.downloadSigner != nil {
		return h.downloadSigner(ctx, acct, sha, h.downloadTTL)
	}
	return ports.SignedURL{}, fmt.Errorf("%w: blob storage adapter does not support signed GET URLs", ports.ErrUpstreamUnavailable)
}

func (h *Handler) attachDownloadURL(ctx context.Context, acct, sha string, dst *gen.Blob) {
	signed, err := h.issueDownloadURL(ctx, acct, sha)
	if err != nil || signed.URL == "" {
		return
	}
	u := signed.URL
	dst.DownloadUrl = &u
	if !signed.ExpiresAt.IsZero() {
		exp := signed.ExpiresAt.UTC()
		dst.DownloadExpiresAt = &exp
	}
}

func (h *Handler) deleteStagedObject(ctx context.Context, staged stagedBlobStore, uploadID, sha string) {
	if err := staged.DeleteStaged(ctx, uploadID, sha); err != nil && !errors.Is(err, ports.ErrNotFound) {
		h.logger.LogAttrs(ctx, slog.LevelWarn, LogEvent,
			slog.String("account_id", ""),
			slog.String("bot_id", ""),
			slog.String("run_id", ""),
			slog.String("outcome", "delete_staged_failed"),
		)
	}
}

func (h *Handler) purgeUnverifiedObjectIfUnfinalized(ctx context.Context, sha string) {
	// Never purge a canonical object if authoritative metadata already finalized it.
	if _, err := h.meta.Get(ctx, sha); err == nil {
		return
	}
	del, ok := h.blobs.(objectDeleter)
	if !ok {
		return
	}
	if err := del.Delete(ctx, sha); err != nil && !errors.Is(err, ports.ErrNotFound) {
		h.logger.LogAttrs(ctx, slog.LevelWarn, LogEvent,
			slog.String("account_id", ""),
			slog.String("bot_id", ""),
			slog.String("run_id", ""),
			slog.String("outcome", "purge_unverified_failed"),
		)
	}
}

type tierPatch struct {
	deviceID    string
	sha         string
	tier        gen.StorageTier
	hasTier     bool
	category    gen.StorageCategory
	hasCategory bool
	pinned      bool
	hasPinned   bool
	sizeBytes   int64
	cloudSynced bool
	now         time.Time
}

func (h *Handler) inTierTx(ctx context.Context, fn func(context.Context) error) error {
	if h.tierTx != nil {
		return h.tierTx.InTx(ctx, fn)
	}
	return fn(ctx)
}

func (h *Handler) upsertTierMetadata(ctx context.Context, patch tierPatch) (gen.StorageTier, gen.StorageCategory, bool) {
	tier := gen.Cloud
	if patch.hasTier && patch.tier.Valid() {
		tier = patch.tier
	}
	category := gen.Artifacts
	if patch.hasCategory && patch.category.Valid() {
		category = patch.category
	}
	pinned := false
	if patch.hasPinned {
		pinned = patch.pinned
	}

	if h.tiers == nil || patch.deviceID == "" {
		return tier, category, pinned
	}

	h.tierMu.Lock()
	defer h.tierMu.Unlock()

	err := h.inTierTx(ctx, func(txCtx context.Context) error {
		// Match existing rows by (device_id, blob_sha) WITHOUT restricting to
		// `artifacts` so non-artifacts rows (e.g. `recordings`) are found and
		// updated in place without clobbering omitted fields.
		page, listErr := h.tiers.List(txCtx, ports.ListOpts{
			Limit: 50,
			Filter: map[string]string{
				"device_id": patch.deviceID,
				"blob_sha":  patch.sha,
			},
		})

		var existing *prodcap.StorageObjectTier
		if listErr == nil && len(page.Items) > 0 {
			if patch.hasCategory {
				for i := range page.Items {
					if page.Items[i].Category == string(patch.category) {
						existing = &page.Items[i]
						break
					}
				}
			}
			if existing == nil {
				existing = &page.Items[0]
			}
		}

		var existingID string
		cloudSynced := patch.cloudSynced
		sizeBytes := patch.sizeBytes

		if existing != nil {
			existingID = existing.ID
			if !patch.hasTier {
				if t := gen.StorageTier(existing.Tier); t.Valid() {
					tier = t
				}
			}
			if !patch.hasCategory {
				if c := gen.StorageCategory(existing.Category); c.Valid() {
					category = c
				}
			}
			if !patch.hasPinned {
				pinned = existing.Pinned
			}
			cloudSynced = existing.CloudSynced || patch.cloudSynced
			if sizeBytes == 0 && existing.SizeBytes > 0 {
				sizeBytes = existing.SizeBytes
			}
		}

		row := prodcap.StorageObjectTier{
			ID:             existingID,
			DeviceID:       patch.deviceID,
			BlobSHA:        patch.sha,
			Category:       string(category),
			Tier:           string(tier),
			SizeBytes:      sizeBytes,
			Pinned:         pinned,
			CloudSynced:    cloudSynced,
			LastAccessedAt: patch.now,
		}
		return h.tiers.Put(txCtx, row)
	})
	if err != nil {
		acct, _ := ports.RequireAccount(ctx)
		h.logOutcome(ctx, slog.LevelWarn, acct, "", "", "tier_upsert_failed")
	}
	return tier, category, pinned
}

func (h *Handler) touchTierOnRead(
	ctx context.Context,
	deviceID string,
	sha string,
	now time.Time,
) (gen.StorageTier, gen.StorageCategory, bool, string) {
	tier := gen.Cloud
	category := gen.Artifacts
	pinned := false
	resolvedDev := deviceID

	// Only mutate device-scoped tier metadata when `device_id` was explicitly
	// provided on GetBlob; omitting `device_id` must never cross-mutate an
	// arbitrary device's `storage_object_tiers` row.
	if h.tiers == nil || deviceID == "" {
		return tier, category, pinned, resolvedDev
	}

	h.tierMu.Lock()
	defer h.tierMu.Unlock()

	err := h.inTierTx(ctx, func(txCtx context.Context) error {
		page, listErr := h.tiers.List(txCtx, ports.ListOpts{
			Limit: 1,
			Filter: map[string]string{
				"device_id": deviceID,
				"blob_sha":  sha,
			},
		})
		if listErr != nil || len(page.Items) == 0 {
			return listErr
		}

		row := page.Items[0]
		if t := gen.StorageTier(row.Tier); t.Valid() {
			tier = t
		}
		if c := gen.StorageCategory(row.Category); c.Valid() {
			category = c
		}
		pinned = row.Pinned
		resolvedDev = row.DeviceID

		row.CloudSynced = true
		row.LastAccessedAt = now
		return h.tiers.Put(txCtx, row)
	})
	if err != nil {
		acct, _ := ports.RequireAccount(ctx)
		h.logOutcome(ctx, slog.LevelWarn, acct, "", "", "tier_touch_failed")
	}
	return tier, category, pinned, resolvedDev
}

func (h *Handler) recordStorageUsage(
	ctx context.Context,
	acct, botID, runID, sha string,
	sizeBytes int64,
	op string,
	at time.Time,
) {
	if h.meter == nil {
		return
	}

	sku := SKUStorageUpload
	unitKind := ports.UsageUnitGBMonth
	if op == "egress" {
		sku = SKUStorageEgress
		unitKind = ports.UsageUnitGBEgress
	}

	rec := ports.UsageRecord{
		IdempotencyKey: fmt.Sprintf("storage:%s:%s:%s", acct, sha, op),
		AccountID:      acct,
		BotID:          botID,
		RunID:          runID,
		At:             at,
		Kind:           ports.UsageKindStorage,
		CallKind:       ports.CallKindResource,
		HostedBy:       ports.HostedByHugoCloud,
		Provider:       "gcs",
		SKU:            sku,
		UnitKind:       unitKind,
		Bytes:          sizeBytes,
		StorageOp:      op,
		Outcome:        ports.UsageOutcomeOK,
	}
	if _, err := h.meter.Record(ctx, rec); err != nil {
		h.logOutcome(ctx, slog.LevelWarn, acct, botID, runID, "meter_record_failed")
	}
}

func (h *Handler) logOutcome(ctx context.Context, level slog.Level, acct, botID, runID, outcome string) {
	if h.logger == nil {
		return
	}
	h.logger.LogAttrs(ctx, level, LogEvent,
		slog.String("account_id", acct),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	)
}

func shouldReturnJSON(r *http.Request, redirectParam *bool) bool {
	if redirectParam != nil {
		return !*redirectParam
	}
	if r == nil {
		return false
	}
	for _, raw := range r.Header.Values("Accept") {
		for _, part := range strings.Split(raw, ",") {
			mediaType, _, _ := strings.Cut(part, ";")
			if strings.EqualFold(strings.TrimSpace(mediaType), httpx.ContentTypeJSON) {
				return true
			}
		}
	}
	return false
}

func resolveTenantContext(r *http.Request) (context.Context, string, bool) {
	if r == nil {
		return nil, "", false
	}
	ctx := r.Context()
	if acct, err := ports.RequireAccount(ctx); err == nil && strings.TrimSpace(acct) != "" {
		return ctx, strings.TrimSpace(acct), true
	}
	if p, ok := authzenforcer.PrincipalFromContext(ctx); ok && strings.TrimSpace(p.AccountID) != "" {
		acct := strings.TrimSpace(p.AccountID)
		return ports.WithAccount(ctx, acct), acct, true
	}
	return ctx, "", false
}

func decodeStrictJSON(body io.Reader, dst any) error {
	if body == nil {
		return errors.New("empty request body")
	}
	dec := json.NewDecoder(body)
	dec.UseNumber()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("unexpected trailing tokens after JSON object")
	}
	return nil
}

func isValidIdempotencyKey(raw string) bool {
	key := strings.TrimSpace(raw)
	if key == "" || len(key) > httpx.MaxIdempotencyKeyLength {
		return false
	}
	for i := 0; i < len(key); i++ {
		if key[i] < 0x21 || key[i] > 0x7e {
			return false
		}
	}
	return true
}

func isValidULIDToken(s string) bool {
	if len(s) != ulidLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= '0' && c <= '9') ||
			(c >= 'A' && c <= 'Z') ||
			(c >= 'a' && c <= 'z') ||
			c == '_' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}

func boolPtr(v bool) *bool { return &v }

func strPtr(v string) *string { return &v }

func blobContentType(ct *string) string {
	if ct == nil || strings.TrimSpace(*ct) == "" {
		return gcs.DefaultContentType
	}
	return strings.TrimSpace(*ct)
}

func (h *Handler) putBlobMeta(ctx context.Context, row devices.Blob) error {
	if pia, ok := h.meta.(blobMetaPutIfAbsent); ok {
		_, err := pia.PutIfAbsent(ctx, row)
		return err
	}
	return h.meta.Put(ctx, row)
}

// --- Server composition & hugo-cloud WireApp ---

// blobsServer wraps a base gen.ServerInterface to serve CreateBlobUpload and
// GetBlob while delegating every other OpenAPI operation to base.
type blobsServer struct {
	gen.ServerInterface
	handler *Handler

	base gen.ServerInterface
	app  *app.App
	once sync.Once
}

// WrapServer composes h onto base so CreateBlobUpload and GetBlob are served
// by h while every other operation delegates to base (defaulting to
// gen.Unimplemented{}).
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newBlobsServer(base, h, nil)
	s.resolve()
	return s
}

func newBlobsServer(base gen.ServerInterface, h *Handler, a *app.App) *blobsServer {
	if prev, ok := base.(*blobsServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	return &blobsServer{handler: h, base: base, app: a}
}

func (s *blobsServer) resolve() {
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

func (s *blobsServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *blobsServer) CreateBlobUpload(w http.ResponseWriter, r *http.Request, params gen.CreateBlobUploadParams) {
	s.handler.CreateBlobUpload(w, r, params)
}

func (s *blobsServer) GetBlob(w http.ResponseWriter, r *http.Request, sha string, params gen.GetBlobParams) {
	s.handler.GetBlob(w, r, sha, params)
}

// WireApp wires the GCS blob store, devices.BlobMetaRepo, CR-009
// StorageObjectTierRepo, CR-012 billing UsageMeter, and `createBlobUpload` /
// `getBlob` HTTP handlers into hugo-cloud's API App from `cmd/hugo-cloud/wire.go`.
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

	devDialect := devices.DialectPostgres
	bilDialect := storebilling.DialectPostgres
	prodDialect := prodcap.DialectPostgres
	if core.Dialect() == corestore.DialectSQLite {
		devDialect = devices.DialectSQLite
		bilDialect = storebilling.DialectSQLite
		prodDialect = prodcap.DialectSQLite
	}

	devStore, err := devices.NewStore(core.DB(), devDialect, devices.WithLogger(a.Logger), devices.WithClock(a.Clock))
	if err != nil {
		logWireFailure(a.Logger, "wire_devices_store_failed")
		markBlobsNotReady(a, err)
		return
	}
	a.Repos.Register("devices.store", devStore)
	a.Repos.Register("devices.blobs", devStore.Blobs)

	blobStore := a.Blobs
	if blobStore == nil {
		gcsStore, gcsErr := buildGCSStoreFromApp(a)
		if gcsErr != nil {
			logWireFailure(a.Logger, "wire_gcs_store_failed")
			markBlobsNotReady(a, gcsErr)
			return
		}
		blobStore = gcsStore
		a.Blobs = gcsStore
	}

	tierStore, tierTx, tierErr := resolveTierStoreAndTx(a, core, prodDialect)
	if tierErr != nil {
		logWireFailure(a.Logger, "wire_prodcap_store_failed")
		markBlobsNotReady(a, tierErr)
		return
	}

	var usageMeter ports.UsageMeter
	if rawMeter, ok := a.Repos.Lookup("billing.meter"); ok {
		if um, ok := rawMeter.(ports.UsageMeter); ok {
			usageMeter = um
		}
	}
	if usageMeter == nil {
		if bilStore, bilErr := storebilling.New(bilDialect, core.DB(), storebilling.WithClock(a.Clock), storebilling.WithLogger(a.Logger)); bilErr == nil {
			var instr *telemetry.Instruments
			if a.Telemetry != nil {
				instr = a.Telemetry.Instruments
			}
			if m, mErr := meter.New(
				bilStore,
				meter.WithClock(a.Clock),
				meter.WithLogger(a.Logger),
				meter.WithInstruments(instr),
			); mErr == nil {
				usageMeter = m
				a.Repos.Register("billing.meter", m)
			}
		}
	}

	h, err := NewHandler(Config{
		Blobs:           blobStore,
		Meta:            devStore.Blobs,
		Tiers:           tierStore,
		TierTx:          tierTx,
		Meter:           usageMeter,
		IdempotencyRepo: a.Repos.Idempotency,
		Clock:           a.Clock,
		Logger:          a.Logger,
	})
	if err != nil {
		logWireFailure(a.Logger, "wire_handler_failed")
		markBlobsNotReady(a, err)
		return
	}

	srv := newBlobsServer(a.Server, h, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
}

// resolveTierStoreAndTx pairs StorageObjectTierStore with the exact ports.Tx
// whose InTx context key matches the repo. In hugo-cloud's startup sequence,
// mcpskills.WireCloud populates a.Tx before prodcap.WireCloud runs, so a.Tx
// typically points to *mcpskills.Store rather than the *prodcap.Store that owns
// StorageObjectTierRepo. When a matching *prodcap.Store is not already
// registered, this constructs a paired *prodcap.Store over core.DB() so List
// and Put always execute inside one SQL transaction with PostgreSQL RLS
// app.account_id set.
func resolveTierStoreAndTx(a *app.App, core *corestore.Store, dialect prodcap.Dialect) (StorageObjectTierStore, ports.Tx, error) {
	if rawStore, ok := a.Repos.Lookup("prodcap.store"); ok {
		if ps, ok := rawStore.(*prodcap.Store); ok && ps != nil {
			return ps.StorageObjectTiers(), ps, nil
		}
	}

	if rawTiers, ok := a.Repos.Lookup(prodcap.RepoNameStorageObjectTiers); ok {
		if repo, ok := rawTiers.(*prodcap.StorageObjectTierRepo); ok && repo != nil {
			if ps, ok := a.Tx.(*prodcap.Store); ok && ps != nil && ps.StorageObjectTiers() == repo {
				return repo, ps, nil
			}
			ps, err := prodcap.NewFromGORM(core.DB(), dialect, prodcap.WithLogger(a.Logger), prodcap.WithClock(a.Clock))
			if err != nil {
				return nil, nil, err
			}
			return ps.StorageObjectTiers(), ps, nil
		}
		if ts, ok := rawTiers.(StorageObjectTierStore); ok && ts != nil {
			return ts, a.Tx, nil
		}
	}

	if core != nil && core.DB() != nil && core.DB().Migrator().HasTable(&prodcap.StorageObjectTier{}) {
		ps, err := prodcap.NewFromGORM(core.DB(), dialect, prodcap.WithLogger(a.Logger), prodcap.WithClock(a.Clock))
		if err != nil {
			return nil, nil, err
		}
		return ps.StorageObjectTiers(), ps, nil
	}

	return nil, nil, nil
}

func markBlobsNotReady(a *app.App, err error) {
	if a == nil || err == nil {
		return
	}
	a.AddReadinessCheck("blobs", func(context.Context) error {
		return err
	})
}

func buildGCSStoreFromApp(a *app.App) (*gcs.Store, error) {
	bucket := strings.TrimSpace(a.Config.BlobsBucket)
	if bucket == "" {
		bucket = DefaultBlobsBucket
	}

	lookup := func(key string) string {
		if a.Secrets != nil {
			if v, err := a.Secrets.Get(context.Background(), "env:"+key); err == nil && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
		return strings.TrimSpace(os.Getenv(key))
	}

	emulatorHost := lookup("STORAGE_EMULATOR_HOST")
	publicEndpoint := lookup("STORAGE_PUBLIC_URL")
	if emulatorHost != "" && publicEndpoint == "" {
		publicEndpoint = gcs.DefaultEmulatorPublicEndpoint(emulatorHost)
	}
	signingEmail := lookup("GCS_SIGNING_EMAIL")

	var saJSON []byte
	if rawSA := lookup("GCS_SERVICE_ACCOUNT_JSON"); rawSA != "" {
		saJSON = []byte(rawSA)
	} else if credPath := lookup("GOOGLE_APPLICATION_CREDENTIALS"); credPath != "" {
		if data, err := os.ReadFile(credPath); err == nil {
			saJSON = data
		}
	}

	var privKeyPEM []byte
	if rawKey := lookup("GCS_SIGNING_PRIVATE_KEY"); rawKey != "" {
		privKeyPEM = []byte(rawKey)
	}

	return gcs.New(gcs.Config{
		Bucket:             bucket,
		EmulatorHost:       emulatorHost,
		PublicEndpoint:     publicEndpoint,
		SigningEmail:       signingEmail,
		PrivateKeyPEM:      privKeyPEM,
		ServiceAccountJSON: saJSON,
		Clock:              a.Clock,
		Logger:             a.Logger,
	})
}

func logWireFailure(logger *slog.Logger, outcome string) {
	if logger == nil {
		return
	}
	logger.LogAttrs(context.Background(), slog.LevelError, LogEvent,
		slog.String("account_id", ""),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
}

func scopeIdempotencyKey(ctx context.Context, rawKey string) string {
	var principalScope string
	if p, ok := authzenforcer.PrincipalFromContext(ctx); ok {
		principalScope = strings.Join([]string{
			strings.TrimSpace(p.AuthMethod),
			strings.TrimSpace(p.Subject),
			strings.TrimSpace(p.UserID),
		}, "|")
	}
	sum := sha256.Sum256([]byte(principalScope + "\x00" + rawKey))
	return hex.EncodeToString(sum[:])
}

func newUploadID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("blobs: generate upload_id: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

func isValidUploadID(id string) bool {
	if len(id) < 8 || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		ok := (c >= '0' && c <= '9') ||
			(c >= 'a' && c <= 'z') ||
			(c >= 'A' && c <= 'Z') ||
			c == '_' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}

type trackedStagingUpload struct {
	id        string
	expiresAt time.Time
}

type stagingTracker struct {
	mu      sync.Mutex
	clock   ports.Clock
	entries map[string][]trackedStagingUpload
}

func newStagingTracker(clk ports.Clock) *stagingTracker {
	if clk == nil {
		clk = ports.RealClock{}
	}
	return &stagingTracker{
		clock:   clk,
		entries: make(map[string][]trackedStagingUpload),
	}
}

func (s *stagingTracker) key(acct, sha string) string {
	return acct + ":" + sha
}

func (s *stagingTracker) add(acct, sha, uploadID string, expiresAt time.Time) {
	if s == nil || uploadID == "" {
		return
	}
	now := s.clock.Now().UTC()
	k := s.key(acct, sha)

	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.entries) >= maxTrackedStagingKeys {
		for ek, list := range s.entries {
			kept := filterLiveStaging(list, now)
			if len(kept) == 0 {
				delete(s.entries, ek)
			} else {
				s.entries[ek] = kept
			}
		}
		if len(s.entries) >= maxTrackedStagingKeys {
			for ek := range s.entries {
				delete(s.entries, ek)
				break
			}
		}
	}

	cur := filterLiveStaging(s.entries[k], now)
	// Prepend newest upload ID so finalize checks the latest upload first.
	next := make([]trackedStagingUpload, 0, len(cur)+1)
	next = append(next, trackedStagingUpload{id: uploadID, expiresAt: expiresAt})
	for _, item := range cur {
		if item.id != uploadID {
			next = append(next, item)
		}
	}
	if len(next) > maxTrackedUploadsPerKey {
		next = next[:maxTrackedUploadsPerKey]
	}
	s.entries[k] = next
}

func (s *stagingTracker) list(acct, sha string) []string {
	if s == nil {
		return nil
	}
	now := s.clock.Now().UTC()
	k := s.key(acct, sha)

	s.mu.Lock()
	defer s.mu.Unlock()

	cur := filterLiveStaging(s.entries[k], now)
	if len(cur) == 0 {
		delete(s.entries, k)
		return nil
	}
	s.entries[k] = cur
	out := make([]string, len(cur))
	for i, item := range cur {
		out[i] = item.id
	}
	return out
}

func (s *stagingTracker) remove(acct, sha, uploadID string) {
	if s == nil || uploadID == "" {
		return
	}
	k := s.key(acct, sha)

	s.mu.Lock()
	defer s.mu.Unlock()

	cur := s.entries[k]
	if len(cur) == 0 {
		return
	}
	kept := cur[:0]
	for _, item := range cur {
		if item.id != uploadID {
			kept = append(kept, item)
		}
	}
	if len(kept) == 0 {
		delete(s.entries, k)
	} else {
		s.entries[k] = kept
	}
}

func filterLiveStaging(in []trackedStagingUpload, now time.Time) []trackedStagingUpload {
	if len(in) == 0 {
		return nil
	}
	out := make([]trackedStagingUpload, 0, len(in))
	for _, item := range in {
		// Retain briefly past URL expiry so a client that finished PUT right
		// before expiry can still finalize.
		if !item.expiresAt.IsZero() && now.After(item.expiresAt.Add(5*time.Minute)) {
			continue
		}
		out = append(out, item)
	}
	return out
}

// nonTransientIdempotencyRepo wraps an idempotency repository so transient
// pre-upload finalize errors (404 not_found when PUT has not completed yet, and
// 422 validation_failed on corrupt upload before retry) are never cached.
type nonTransientIdempotencyRepo struct {
	inner ports.Repo[httpx.IdempotencyRecord]
}

func (r *nonTransientIdempotencyRepo) Get(ctx context.Context, id string) (httpx.IdempotencyRecord, error) {
	return r.inner.Get(ctx, id)
}

func (r *nonTransientIdempotencyRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[httpx.IdempotencyRecord], error) {
	return r.inner.List(ctx, opts)
}

func (r *nonTransientIdempotencyRepo) Put(ctx context.Context, v httpx.IdempotencyRecord) error {
	if v.StatusCode == http.StatusNotFound || v.StatusCode == http.StatusUnprocessableEntity {
		return nil
	}
	return r.inner.Put(ctx, v)
}

func (r *nonTransientIdempotencyRepo) Delete(ctx context.Context, id string) error {
	return r.inner.Delete(ctx, id)
}

type memoryIdempotencyRepo struct {
	mu         sync.Mutex
	clock      ports.Clock
	maxEntries int
	total      int
	records    map[string]map[string]httpx.IdempotencyRecord
}

func newMemoryIdempotencyRepo(clk ports.Clock, maxEntries int) *memoryIdempotencyRepo {
	if clk == nil {
		clk = ports.RealClock{}
	}
	if maxEntries <= 0 {
		maxEntries = defaultMaxIdempotencyEntries
	}
	return &memoryIdempotencyRepo{
		clock:      clk,
		maxEntries: maxEntries,
		records:    make(map[string]map[string]httpx.IdempotencyRecord),
	}
}

func (m *memoryIdempotencyRepo) isExpired(rec httpx.IdempotencyRecord, now time.Time) bool {
	return !rec.ExpiresAt.IsZero() && !now.Before(rec.ExpiresAt)
}

func (m *memoryIdempotencyRepo) pruneExpiredLocked(now time.Time) {
	for acct, bucket := range m.records {
		for id, rec := range bucket {
			if m.isExpired(rec, now) {
				delete(bucket, id)
				m.total--
			}
		}
		if len(bucket) == 0 {
			delete(m.records, acct)
		}
	}
}

func (m *memoryIdempotencyRepo) evictOldestLocked() {
	var (
		victimAcct string
		victimID   string
		victimRec  httpx.IdempotencyRecord
		found      bool
	)
	for acct, bucket := range m.records {
		for id, rec := range bucket {
			if !found ||
				rec.ExpiresAt.Before(victimRec.ExpiresAt) ||
				(rec.ExpiresAt.Equal(victimRec.ExpiresAt) && rec.CreatedAt.Before(victimRec.CreatedAt)) {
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

func (m *memoryIdempotencyRepo) Get(ctx context.Context, id string) (httpx.IdempotencyRecord, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return httpx.IdempotencyRecord{}, err
	}
	now := m.clock.Now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.records[acct][id]
	if !ok {
		return httpx.IdempotencyRecord{}, ports.ErrNotFound
	}
	if m.isExpired(rec, now) {
		delete(m.records[acct], id)
		m.total--
		if len(m.records[acct]) == 0 {
			delete(m.records, acct)
		}
		return httpx.IdempotencyRecord{}, ports.ErrNotFound
	}
	return httpx.CloneIdempotencyRecord(rec), nil
}

func (m *memoryIdempotencyRepo) List(ctx context.Context, _ ports.ListOpts) (ports.Page[httpx.IdempotencyRecord], error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Page[httpx.IdempotencyRecord]{}, err
	}
	now := m.clock.Now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneExpiredLocked(now)
	items := make([]httpx.IdempotencyRecord, 0, len(m.records[acct]))
	for _, rec := range m.records[acct] {
		items = append(items, httpx.CloneIdempotencyRecord(rec))
	}
	return ports.Page[httpx.IdempotencyRecord]{Items: items}, nil
}

func (m *memoryIdempotencyRepo) Put(ctx context.Context, v httpx.IdempotencyRecord) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	now := m.clock.Now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.records[acct] != nil {
		if _, exists := m.records[acct][v.ID]; exists {
			m.records[acct][v.ID] = httpx.CloneIdempotencyRecord(v)
			return nil
		}
	}

	if m.total >= m.maxEntries {
		m.pruneExpiredLocked(now)
		for m.total >= m.maxEntries {
			m.evictOldestLocked()
		}
	}

	if m.records[acct] == nil {
		m.records[acct] = make(map[string]httpx.IdempotencyRecord)
	}
	m.records[acct][v.ID] = httpx.CloneIdempotencyRecord(v)
	m.total++
	return nil
}

func (m *memoryIdempotencyRepo) Delete(ctx context.Context, id string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.records[acct][id]; !ok {
		return ports.ErrNotFound
	}
	delete(m.records[acct], id)
	m.total--
	if len(m.records[acct]) == 0 {
		delete(m.records, acct)
	}
	return nil
}

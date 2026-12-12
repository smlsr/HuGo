// Package blobs implements HUGO's cloud blob upload, SHA-256 deduplication,
// finalize digest verification, signed GET download redirect/metadata,
// CR-009 storage tiering metadata, and CR-012 storage usage metering handlers
// for `POST /api/v1/blobs/uploads` (`createBlobUpload`) and
// `GET /api/v1/blobs/{sha}` (`getBlob`).
package blobs

import (
	"context"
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

	maxContentTypeLen = 255
	ulidLen           = 26
)

// StorageObjectTierStore is the narrow CR-009 repository subset used by blobs
// handlers to persist and refresh `storage_object_tiers` rows.
// Satisfied by *prodcap.StorageObjectTierRepo.
type StorageObjectTierStore interface {
	List(ctx context.Context, opts ports.ListOpts) (ports.Page[prodcap.StorageObjectTier], error)
	Put(ctx context.Context, v prodcap.StorageObjectTier) error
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

	// Meter optionally records CR-012 storage upload and egress usage rows plus
	// `hugo.usage.storage_bytes` OTel counters.
	Meter ports.UsageMeter

	// IdempotencyRepo optionally stores Idempotency-Key replay records for
	// `POST /api/v1/blobs/uploads`. When nil, an in-memory tenant-scoped store
	// is used so `Idempotency-Key` replay and 409 reuse detection always work.
	IdempotencyRepo ports.Repo[httpx.IdempotencyRecord]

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
	meter          ports.UsageMeter
	idempotency    *httpx.IdempotencyMiddleware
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
		idemRepo = newMemoryIdempotencyRepo()
	}
	idemMW := httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
		Repo:  idemRepo,
		Clock: clk,
	})

	return &Handler{
		blobs:          cfg.Blobs,
		meta:           cfg.Meta,
		tiers:          cfg.Tiers,
		meter:          cfg.Meter,
		idempotency:    idemMW,
		downloadSigner: cfg.DownloadSigner,
		clock:          clk,
		logger:         logger,
		uploadTTL:      uploadTTL,
		downloadTTL:    downloadTTL,
		maxUploadBytes: maxUpload,
	}, nil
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
		h.idempotency.Middleware(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			h.serveCreateBlobUpload(w, req, req.Context(), acct, params)
		})).ServeHTTP(w, rWithTenant)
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
	size        int64
	hasSize     bool
	contentType string
	finalize    bool
	tier        gen.StorageTier
	category    gen.StorageCategory
	pinned      bool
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

	// CR-009: companion blob writes default to `cloud` tier and `artifacts` category.
	out.tier = gen.Cloud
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
	}

	out.category = gen.Artifacts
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
	}

	if pinned, hasPinned, err := optBoolField(req, "pinned"); err != nil {
		return out, &httpx.FieldError{Field: "/pinned", Message: "pinned must be a boolean"}
	} else if hasPinned {
		out.pinned = pinned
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
		tier, category, pinned := h.upsertTierMetadata(ctx, in.deviceID, existing.SHA256, in.tier, in.category, existing.Size, in.pinned, true, now)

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

	// 2. Blob does not exist yet for this account: issue a short-lived signed PUT URL.
	signed, err := h.issueUploadURL(ctx, ports.SignedUploadRequest{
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

	tier, category, pinned := h.upsertTierMetadata(ctx, in.deviceID, in.sha256, in.tier, in.category, in.size, in.pinned, false, now)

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
		tier, category, pinned := h.upsertTierMetadata(ctx, in.deviceID, existing.SHA256, in.tier, in.category, existing.Size, in.pinned, true, now)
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
		return
	}
	if !errors.Is(err, ports.ErrNotFound) {
		h.logOutcome(ctx, slog.LevelError, acct, in.botID, in.runID, "meta_lookup_failed")
		httpx.FromError(w, r, err)
		return
	}

	// 2. Stream uploaded bytes from object storage and verify exact SHA-256 digest.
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
		h.purgeUnverifiedObject(ctx, in.sha256)
		h.logOutcome(ctx, slog.LevelWarn, acct, in.botID, in.runID, "finalize_payload_too_large")
		httpx.ErrorContext(w, ctx, http.StatusRequestEntityTooLarge, httpx.CodePayloadTooLarge, errors.New("uploaded blob exceeds maximum allowed size"))
		return
	}

	actualSHA := hex.EncodeToString(hasher.Sum(nil))
	if actualSHA != in.sha256 {
		h.purgeUnverifiedObject(ctx, in.sha256)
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

	// 3. Digest verified: persist relational metadata, CR-009 tier row, and CR-012 usage row.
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
		return
	}

	tier, category, pinned := h.upsertTierMetadata(ctx, in.deviceID, in.sha256, in.tier, in.category, actualSize, in.pinned, true, now)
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

func (h *Handler) issueUploadURL(ctx context.Context, req ports.SignedUploadRequest) (ports.SignedURL, error) {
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

func (h *Handler) purgeUnverifiedObject(ctx context.Context, sha string) {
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

func (h *Handler) upsertTierMetadata(
	ctx context.Context,
	deviceID string,
	sha string,
	tier gen.StorageTier,
	category gen.StorageCategory,
	sizeBytes int64,
	pinned bool,
	cloudSynced bool,
	now time.Time,
) (gen.StorageTier, gen.StorageCategory, bool) {
	if tier == "" {
		tier = gen.Cloud
	}
	if category == "" {
		category = gen.Artifacts
	}
	if h.tiers == nil || deviceID == "" {
		return tier, category, pinned
	}

	var existingID string
	page, err := h.tiers.List(ctx, ports.ListOpts{
		Limit: 1,
		Filter: map[string]string{
			"device_id": deviceID,
			"blob_sha":  sha,
			"category":  string(category),
		},
	})
	if err == nil && len(page.Items) > 0 {
		existingID = page.Items[0].ID
	}

	row := prodcap.StorageObjectTier{
		ID:             existingID,
		DeviceID:       deviceID,
		BlobSHA:        sha,
		Category:       string(category),
		Tier:           string(tier),
		SizeBytes:      sizeBytes,
		Pinned:         pinned,
		CloudSynced:    cloudSynced,
		LastAccessedAt: now,
	}
	if putErr := h.tiers.Put(ctx, row); putErr != nil {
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

	if h.tiers == nil {
		return tier, category, pinned, resolvedDev
	}

	filter := map[string]string{"blob_sha": sha}
	if deviceID != "" {
		filter["device_id"] = deviceID
	}
	page, err := h.tiers.List(ctx, ports.ListOpts{
		Limit:  1,
		Filter: filter,
	})
	if err != nil || len(page.Items) == 0 {
		return tier, category, pinned, resolvedDev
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
	if putErr := h.tiers.Put(ctx, row); putErr != nil {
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
	if core.Dialect() == corestore.DialectSQLite {
		devDialect = devices.DialectSQLite
		bilDialect = storebilling.DialectSQLite
	}

	devStore, err := devices.NewStore(core.DB(), devDialect, devices.WithLogger(a.Logger), devices.WithClock(a.Clock))
	if err != nil {
		logWireFailure(a.Logger, "wire_devices_store_failed")
		return
	}
	a.Repos.Register("devices.store", devStore)
	a.Repos.Register("devices.blobs", devStore.Blobs)

	blobStore := a.Blobs
	if blobStore == nil {
		gcsStore, gcsErr := buildGCSStoreFromApp(a)
		if gcsErr != nil {
			logWireFailure(a.Logger, "wire_gcs_store_failed")
			return
		}
		blobStore = gcsStore
		a.Blobs = gcsStore
	}

	var tierStore StorageObjectTierStore
	if rawTiers, ok := a.Repos.Lookup(prodcap.RepoNameStorageObjectTiers); ok {
		if ts, ok := rawTiers.(StorageObjectTierStore); ok {
			tierStore = ts
		}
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
		Meter:           usageMeter,
		IdempotencyRepo: a.Repos.Idempotency,
		Clock:           a.Clock,
		Logger:          a.Logger,
	})
	if err != nil {
		logWireFailure(a.Logger, "wire_handler_failed")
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

type memoryIdempotencyRepo struct {
	mu      sync.RWMutex
	records map[string]map[string]httpx.IdempotencyRecord
}

func newMemoryIdempotencyRepo() *memoryIdempotencyRepo {
	return &memoryIdempotencyRepo{
		records: make(map[string]map[string]httpx.IdempotencyRecord),
	}
}

func (m *memoryIdempotencyRepo) Get(ctx context.Context, id string) (httpx.IdempotencyRecord, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return httpx.IdempotencyRecord{}, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, ok := m.records[acct][id]
	if !ok {
		return httpx.IdempotencyRecord{}, ports.ErrNotFound
	}
	return httpx.CloneIdempotencyRecord(rec), nil
}

func (m *memoryIdempotencyRepo) List(ctx context.Context, _ ports.ListOpts) (ports.Page[httpx.IdempotencyRecord], error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Page[httpx.IdempotencyRecord]{}, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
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
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.records[acct] == nil {
		m.records[acct] = make(map[string]httpx.IdempotencyRecord)
	}
	m.records[acct][v.ID] = httpx.CloneIdempotencyRecord(v)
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
	return nil
}

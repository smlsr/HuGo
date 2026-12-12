// Package storage implements HUGO's CR-009 Storage REST API Chi strict
// handlers (`getStorageSummary`, `listStorageObjects`, `putStoragePolicy`,
// `pinStorageObject`, `unpinStorageObject`, `clearLocalCache`) with Casbin
// authorization (`storage:read|write|admin`), Idempotency-Key enforcement,
// and tenant isolation (CAP-STORAGE-CORE).
package storage

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"github.com/go-chi/chi/v5"
	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	cachemanager "github.com/hugo-ai/hugo/internal/cache/manager"
	cloudapp "github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	storeprodcap "github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

const (
	// LogEvent is the canonical structured log component for CAP-STORAGE-CORE API calls.
	LogEvent = "cap.cap_storage_core"

	defaultMaxIdempotencyEntries = 4096
	crockfordBase32Alphabet      = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
)

// DeviceLookup optionally inspects the relational devices table for cross-tenant
// ownership checks and per-account default device resolution.
type DeviceLookup interface {
	DeviceOwnedByOtherTenant(ctx context.Context, accountID, deviceID string) (bool, error)
	DefaultDeviceForAccount(ctx context.Context, accountID string) (string, error)
}

// Config configures the Storage API Handler.
type Config struct {
	Manager         *cachemanager.Manager
	DeviceLookup    DeviceLookup
	IdempotencyRepo ports.Repo[httpx.IdempotencyRecord]
	Clock           ports.Clock
	Logger          *slog.Logger
}

// Handler implements the 6 Storage API operations matching gen.StrictServerInterface.
type Handler struct {
	manager      *cachemanager.Manager
	deviceLookup DeviceLookup
	idempotency  *httpx.IdempotencyMiddleware
	logger       *slog.Logger
}

// NewHandler constructs a Storage API Handler with Idempotency-Key enforcement
// on all mutating endpoints.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.Manager == nil {
		return nil, fmt.Errorf("storage api: cache manager is required")
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	idemRepo := cfg.IdempotencyRepo
	if idemRepo == nil {
		idemRepo = newMemoryIdempotencyRepo(defaultMaxIdempotencyEntries)
	}
	idemMW := httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
		Repo:  idemRepo,
		Clock: clk,
	})
	return &Handler{
		manager:      cfg.Manager,
		deviceLookup: cfg.DeviceLookup,
		idempotency:  idemMW,
		logger:       logger,
	}, nil
}

// Manager returns the underlying CacheManager.
func (h *Handler) Manager() *cachemanager.Manager { return h.manager }

// StorageOperationKeys returns the 6 HTTP route keys owned by this package.
func StorageOperationKeys() map[gen.OperationKey]struct{} {
	authzMap := storageOperationAuthz()
	out := make(map[gen.OperationKey]struct{}, len(authzMap))
	for k := range authzMap {
		out[k] = struct{}{}
	}
	return out
}

func storageOperationAuthz() map[gen.OperationKey]string {
	return map[gen.OperationKey]string{
		{Method: http.MethodGet, Path: "/api/v1/storage/summary"}:              "read",
		{Method: http.MethodGet, Path: "/api/v1/storage/objects"}:              "read",
		{Method: http.MethodPut, Path: "/api/v1/storage/policy"}:               "admin",
		{Method: http.MethodPost, Path: "/api/v1/storage/objects/{sha}/pin"}:   "write",
		{Method: http.MethodPost, Path: "/api/v1/storage/objects/{sha}/unpin"}: "write",
		{Method: http.MethodPost, Path: "/api/v1/storage/cache/clear"}:         "write",
	}
}

// DefaultDeviceIDForAccount deterministically derives a valid 26-character
// Crockford Base32 ULID scoped exclusively to accountID for tenants that have
// not yet registered a device row, storage policy, or tracked object.
// Different accounts never collide on a shared hardcoded device ULID.
func DefaultDeviceIDForAccount(accountID string) string {
	sum := sha256.Sum256([]byte("hugo:default-storage-device:" + strings.TrimSpace(accountID)))
	var buf [26]byte
	// First character in Crockford ULID must be 0..7 (3 bits).
	buf[0] = crockfordBase32Alphabet[sum[0]&0x07]
	for i := 1; i < 26; i++ {
		buf[i] = crockfordBase32Alphabet[sum[i]&0x1F]
	}
	return string(buf[:])
}

func responseHeaders() (version, commit, cacheControl string) {
	v := buildinfo.FullVersion()
	if v == "" {
		v = "dev"
	}
	c := buildinfo.ShortHash()
	if c == "" {
		c = "dev"
	}
	return v, c, "no-store"
}

func newProblem(ctx context.Context, status int, code, detail, pointer string) gen.Problem {
	title := http.StatusText(status)
	if title == "" {
		title = "Error"
	}
	p := gen.Problem{
		Type:   httpx.DefaultProblemType,
		Title:  title,
		Status: status,
		Code:   code,
	}
	if detail != "" {
		p.Detail = &detail
	}
	if pointer != "" {
		p.Pointer = &pointer
	}
	if traceID := httpx.TraceIDFromContext(ctx); traceID != "" {
		p.TraceId = &traceID
	}
	return p
}

func resolveAccountContext(ctx context.Context) (context.Context, string, error) {
	if acct, err := ports.RequireAccount(ctx); err == nil && acct != "" {
		return ctx, acct, nil
	}
	if principal, ok := authzenforcer.PrincipalFromContext(ctx); ok && principal.AccountID != "" {
		return ports.WithAccount(ctx, principal.AccountID), principal.AccountID, nil
	}
	return ctx, "", ports.ErrMissingAccount
}

func isValidULID(s string) bool {
	if len(s) != 26 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isDigit := c >= '0' && c <= '9'
		isCrockfordUpper := (c >= 'A' && c <= 'H') || (c >= 'J' && c <= 'K') || (c >= 'M' && c <= 'N') || (c >= 'P' && c <= 'T') || (c >= 'V' && c <= 'Z')
		if !isDigit && !isCrockfordUpper {
			return false
		}
	}
	return true
}

func isHexSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func (h *Handler) isDeviceOwnedByOtherTenant(ctx context.Context, accountID, deviceID string) (bool, error) {
	other, err := h.manager.DeviceOwnedByOtherTenant(ctx, deviceID)
	if err != nil {
		return false, err
	}
	if other {
		return true, nil
	}
	if h.deviceLookup != nil {
		return h.deviceLookup.DeviceOwnedByOtherTenant(ctx, accountID, deviceID)
	}
	return false, nil
}

// resolveDefaultDeviceID resolves the caller tenant's default device in strict
// precedence order:
//  1. Tenant's first storage_policies / storage_object_tiers device_id.
//  2. Tenant's first row in the relational devices table (account_id = acct).
//  3. Tenant-unique deterministic fallback ULID (never colliding across tenants).
func (h *Handler) resolveDefaultDeviceID(ctx context.Context, accountID string) (string, error) {
	resolved, err := h.manager.ResolveDefaultDeviceID(ctx)
	if err != nil {
		return "", err
	}
	if resolved != "" {
		return resolved, nil
	}
	if h.deviceLookup != nil {
		devID, devErr := h.deviceLookup.DefaultDeviceForAccount(ctx, accountID)
		if devErr != nil {
			return "", devErr
		}
		if devID != "" {
			return devID, nil
		}
	}
	return DefaultDeviceIDForAccount(accountID), nil
}

// findObjectForPinOrUnpin locates the target object by SHA-256 digest.
// When explicitDeviceID is omitted, it checks the tenant's consistent default
// device first (matching GetStorageSummary and ClearLocalCache) and only falls
// back across the tenant's other devices if absent on the default device.
func (h *Handler) findObjectForPinOrUnpin(ctx context.Context, accountID, explicitDeviceID, sha string) (prodcap.StorageObject, error) {
	if explicitDeviceID != "" {
		return h.manager.FindObjectBySHA(ctx, explicitDeviceID, sha)
	}
	defaultDev, err := h.resolveDefaultDeviceID(ctx, accountID)
	if err != nil {
		return prodcap.StorageObject{}, err
	}
	obj, err := h.manager.FindObjectBySHA(ctx, defaultDev, sha)
	if err == nil {
		return obj, nil
	}
	if !errors.Is(err, ports.ErrNotFound) {
		return prodcap.StorageObject{}, err
	}
	return h.manager.FindObjectBySHA(ctx, "", sha)
}

// GetStorageSummary implements GET /api/v1/storage/summary.
func (h *Handler) GetStorageSummary(ctx context.Context, req gen.GetStorageSummaryRequestObject) (gen.GetStorageSummaryResponseObject, error) {
	ctx, acct, err := resolveAccountContext(ctx)
	if err != nil {
		return gen.GetStorageSummary401ApplicationProblemPlusJSONResponse{
			UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(
				newProblem(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "authentication required", ""),
			),
		}, nil
	}

	var deviceID string
	if req.Params.DeviceId != nil && strings.TrimSpace(*req.Params.DeviceId) != "" {
		deviceID = strings.TrimSpace(*req.Params.DeviceId)
		if !isValidULID(deviceID) {
			return gen.GetStorageSummary422ApplicationProblemPlusJSONResponse{
				ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(
					newProblem(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "device_id must be a 26-character ULID", "/query/device_id"),
				),
			}, nil
		}
		other, err := h.isDeviceOwnedByOtherTenant(ctx, acct, deviceID)
		if err != nil {
			return gen.GetStorageSummary500ApplicationProblemPlusJSONResponse{
				InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
					newProblem(ctx, http.StatusInternalServerError, httpx.CodeInternal, "storage lookup failed", ""),
				),
			}, nil
		}
		if other {
			return gen.GetStorageSummary404ApplicationProblemPlusJSONResponse{
				NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(
					newProblem(ctx, http.StatusNotFound, httpx.CodeNotFound, "device not found", ""),
				),
			}, nil
		}
	} else {
		resolved, err := h.resolveDefaultDeviceID(ctx, acct)
		if err != nil {
			return gen.GetStorageSummary500ApplicationProblemPlusJSONResponse{
				InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
					newProblem(ctx, http.StatusInternalServerError, httpx.CodeInternal, "storage lookup failed", ""),
				),
			}, nil
		}
		deviceID = resolved
	}

	sum, err := h.manager.Summary(ctx, deviceID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return gen.GetStorageSummary404ApplicationProblemPlusJSONResponse{
				NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(
					newProblem(ctx, http.StatusNotFound, httpx.CodeNotFound, "device not found", ""),
				),
			}, nil
		}
		if errors.Is(err, ports.ErrInvalidInput) {
			return gen.GetStorageSummary422ApplicationProblemPlusJSONResponse{
				ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(
					newProblem(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, err.Error(), ""),
				),
			}, nil
		}
		return gen.GetStorageSummary500ApplicationProblemPlusJSONResponse{
			InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
				newProblem(ctx, http.StatusInternalServerError, httpx.CodeInternal, "storage summary failed", ""),
			),
		}, nil
	}

	cats := make([]gen.StorageCategoryUsage, 0, len(sum.Categories))
	for _, c := range sum.Categories {
		cats = append(cats, gen.StorageCategoryUsage{
			Category:       gen.StorageCategory(c.Category),
			ObjectCount:    int64(c.ObjectCount),
			TotalBytes:     c.TotalBytes,
			PinnedBytes:    c.PinnedBytes,
			EvictableBytes: c.EvictableBytes,
		})
	}

	ver, commit, cc := responseHeaders()
	return gen.GetStorageSummary200JSONResponse{
		Body: gen.StorageSummary{
			DeviceId:            sum.DeviceID,
			DefaultTier:         gen.StorageTier(sum.DefaultTier),
			CacheCapBytes:       sum.CacheCapBytes,
			TotalBytes:          sum.TotalBytes,
			LocalCacheBytes:     sum.LocalCacheBytes,
			PinnedBytes:         sum.PinnedBytes,
			EvictableBytes:      sum.EvictableBytes,
			ProtectAuthProfiles: true,
			Categories:          cats,
			UpdatedAt:           sum.UpdatedAt.UTC(),
		},
		Headers: gen.GetStorageSummary200ResponseHeaders{
			XHugoVersion: &ver,
			XHugoCommit:  &commit,
			CacheControl: &cc,
		},
	}, nil
}

// ListStorageObjects implements GET /api/v1/storage/objects.
func (h *Handler) ListStorageObjects(ctx context.Context, req gen.ListStorageObjectsRequestObject) (gen.ListStorageObjectsResponseObject, error) {
	ctx, acct, err := resolveAccountContext(ctx)
	if err != nil {
		return gen.ListStorageObjects401ApplicationProblemPlusJSONResponse{
			UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(
				newProblem(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "authentication required", ""),
			),
		}, nil
	}

	var deviceID string
	if req.Params.DeviceId != nil && strings.TrimSpace(*req.Params.DeviceId) != "" {
		deviceID = strings.TrimSpace(*req.Params.DeviceId)
		if !isValidULID(deviceID) {
			return gen.ListStorageObjects422ApplicationProblemPlusJSONResponse{
				ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(
					newProblem(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "device_id must be a 26-character ULID", "/query/device_id"),
				),
			}, nil
		}
		other, err := h.isDeviceOwnedByOtherTenant(ctx, acct, deviceID)
		if err != nil {
			return gen.ListStorageObjects500ApplicationProblemPlusJSONResponse{
				InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
					newProblem(ctx, http.StatusInternalServerError, httpx.CodeInternal, "storage lookup failed", ""),
				),
			}, nil
		}
		if other {
			return gen.ListStorageObjects404ApplicationProblemPlusJSONResponse{
				NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(
					newProblem(ctx, http.StatusNotFound, httpx.CodeNotFound, "device not found", ""),
				),
			}, nil
		}
	}

	filter := prodcap.ListObjectsFilter{
		PinnedOnly: req.Params.Pinned,
	}
	if req.Params.Category != nil {
		cat := prodcap.StorageCategory(strings.TrimSpace(string(*req.Params.Category)))
		if err := cachemanager.ValidateCategory(cat); err != nil {
			return gen.ListStorageObjects422ApplicationProblemPlusJSONResponse{
				ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(
					newProblem(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, err.Error(), "/query/category"),
				),
			}, nil
		}
		filter.Category = cat
	}
	if req.Params.Tier != nil {
		tier := prodcap.StorageTier(strings.TrimSpace(string(*req.Params.Tier)))
		if !tier.Valid() {
			return gen.ListStorageObjects422ApplicationProblemPlusJSONResponse{
				ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(
					newProblem(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "invalid tier (must be cloud, host, or local_cache)", "/query/tier"),
				),
			}, nil
		}
		filter.Tier = tier
	}
	if req.Params.Limit != nil {
		if *req.Params.Limit < 1 || *req.Params.Limit > 200 {
			return gen.ListStorageObjects422ApplicationProblemPlusJSONResponse{
				ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(
					newProblem(ctx, http.StatusUnprocessableEntity, httpx.CodeInvalidLimit, "limit must be between 1 and 200", "/query/limit"),
				),
			}, nil
		}
		filter.Limit = *req.Params.Limit
	}
	var cursor string
	if req.Params.Cursor != nil {
		cursor = strings.TrimSpace(*req.Params.Cursor)
	}

	page, err := h.manager.ListObjectsPage(ctx, deviceID, filter, cursor)
	if err != nil {
		if errors.Is(err, ports.ErrInvalidInput) || errors.Is(err, prodcap.ErrProtectedCategory) {
			return gen.ListStorageObjects422ApplicationProblemPlusJSONResponse{
				ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(
					newProblem(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, err.Error(), ""),
				),
			}, nil
		}
		return gen.ListStorageObjects500ApplicationProblemPlusJSONResponse{
			InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
				newProblem(ctx, http.StatusInternalServerError, httpx.CodeInternal, "list storage objects failed", ""),
			),
		}, nil
	}

	items := make([]gen.StorageObject, 0, len(page.Items))
	for _, o := range page.Items {
		items = append(items, toGenStorageObject(o))
	}
	var nextCursor *string
	if page.NextCursor != "" {
		nc := page.NextCursor
		nextCursor = &nc
	}

	ver, commit, cc := responseHeaders()
	return gen.ListStorageObjects200JSONResponse{
		Body: gen.StorageObjectList{
			Items:      items,
			NextCursor: nextCursor,
		},
		Headers: gen.ListStorageObjects200ResponseHeaders{
			XHugoVersion: &ver,
			XHugoCommit:  &commit,
			CacheControl: &cc,
		},
	}, nil
}

// PutStoragePolicy implements PUT /api/v1/storage/policy (`x-authz: {obj: storage, act: admin}`).
func (h *Handler) PutStoragePolicy(ctx context.Context, req gen.PutStoragePolicyRequestObject) (gen.PutStoragePolicyResponseObject, error) {
	ctx, acct, err := resolveAccountContext(ctx)
	if err != nil {
		return gen.PutStoragePolicy401ApplicationProblemPlusJSONResponse{
			UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(
				newProblem(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "authentication required", ""),
			),
		}, nil
	}
	if req.Body == nil {
		return gen.PutStoragePolicy400ApplicationProblemPlusJSONResponse{
			BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(
				newProblem(ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, "request body is required", ""),
			),
		}, nil
	}

	deviceID := strings.TrimSpace(req.Body.DeviceId)
	if !isValidULID(deviceID) {
		return gen.PutStoragePolicy422ApplicationProblemPlusJSONResponse{
			ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(
				newProblem(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "device_id must be a 26-character ULID", "/device_id"),
			),
		}, nil
	}
	if req.Body.CacheCapBytes <= 0 {
		return gen.PutStoragePolicy422ApplicationProblemPlusJSONResponse{
			ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(
				newProblem(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "cache_cap_bytes must be > 0", "/cache_cap_bytes"),
			),
		}, nil
	}
	if req.Body.ProtectAuthProfiles != nil && !*req.Body.ProtectAuthProfiles {
		return gen.PutStoragePolicy422ApplicationProblemPlusJSONResponse{
			ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(
				newProblem(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "protect_auth_profiles cannot be disabled", "/protect_auth_profiles"),
			),
		}, nil
	}

	other, err := h.isDeviceOwnedByOtherTenant(ctx, acct, deviceID)
	if err != nil {
		return gen.PutStoragePolicy500ApplicationProblemPlusJSONResponse{
			InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
				newProblem(ctx, http.StatusInternalServerError, httpx.CodeInternal, "storage lookup failed", ""),
			),
		}, nil
	}
	if other {
		return gen.PutStoragePolicy404ApplicationProblemPlusJSONResponse{
			NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(
				newProblem(ctx, http.StatusNotFound, httpx.CodeNotFound, "device not found", ""),
			),
		}, nil
	}

	upd := cachemanager.PolicyUpdate{
		DeviceID:            deviceID,
		CacheCapBytes:       req.Body.CacheCapBytes,
		ProtectAuthProfiles: req.Body.ProtectAuthProfiles,
	}
	if req.Body.DefaultTier != nil {
		tier := prodcap.StorageTier(strings.TrimSpace(string(*req.Body.DefaultTier)))
		if !tier.ValidDefault() {
			return gen.PutStoragePolicy422ApplicationProblemPlusJSONResponse{
				ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(
					newProblem(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "default_tier must be cloud or host", "/default_tier"),
				),
			}, nil
		}
		upd.DefaultTier = tier
	}
	if req.Body.EvictionPolicy != nil {
		upd.EvictionPolicy = strings.TrimSpace(string(*req.Body.EvictionPolicy))
	}

	saved, err := h.manager.PutPolicy(ctx, upd)
	if err != nil {
		if errors.Is(err, ports.ErrInvalidInput) || errors.Is(err, prodcap.ErrProtectedCategory) {
			return gen.PutStoragePolicy422ApplicationProblemPlusJSONResponse{
				ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(
					newProblem(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, err.Error(), ""),
				),
			}, nil
		}
		if errors.Is(err, ports.ErrConflict) {
			return gen.PutStoragePolicy409ApplicationProblemPlusJSONResponse{
				ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(
					newProblem(ctx, http.StatusConflict, httpx.CodeConflict, "storage policy conflict", ""),
				),
			}, nil
		}
		return gen.PutStoragePolicy500ApplicationProblemPlusJSONResponse{
			InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
				newProblem(ctx, http.StatusInternalServerError, httpx.CodeInternal, "update storage policy failed", ""),
			),
		}, nil
	}

	ver, commit, cc := responseHeaders()
	return gen.PutStoragePolicy200JSONResponse{
		Body: gen.StoragePolicy{
			Id:                  saved.ID,
			DeviceId:            saved.DeviceID,
			DefaultTier:         gen.StorageTier(saved.DefaultTier),
			CacheCapBytes:       saved.CacheCapBytes,
			EvictionPolicy:      gen.StoragePolicyEvictionPolicy(saved.EvictionPolicy),
			ProtectAuthProfiles: true,
			UpdatedAt:           saved.UpdatedAt.UTC(),
		},
		Headers: gen.PutStoragePolicy200ResponseHeaders{
			XHugoVersion: &ver,
			XHugoCommit:  &commit,
			CacheControl: &cc,
		},
	}, nil
}

// PinStorageObject implements POST /api/v1/storage/objects/{sha}/pin.
func (h *Handler) PinStorageObject(ctx context.Context, req gen.PinStorageObjectRequestObject) (gen.PinStorageObjectResponseObject, error) {
	ctx, acct, err := resolveAccountContext(ctx)
	if err != nil {
		return gen.PinStorageObject401ApplicationProblemPlusJSONResponse{
			UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(
				newProblem(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "authentication required", ""),
			),
		}, nil
	}
	sha := strings.ToLower(strings.TrimSpace(req.Sha))
	if !isHexSHA256(sha) {
		return gen.PinStorageObject422ApplicationProblemPlusJSONResponse{
			ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(
				newProblem(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "sha must be a 64-character lowercase hex SHA-256 digest", "/path/sha"),
			),
		}, nil
	}

	var deviceID string
	if req.Body != nil && req.Body.DeviceId != nil && strings.TrimSpace(*req.Body.DeviceId) != "" {
		deviceID = strings.TrimSpace(*req.Body.DeviceId)
		if !isValidULID(deviceID) {
			return gen.PinStorageObject422ApplicationProblemPlusJSONResponse{
				ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(
					newProblem(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "device_id must be a 26-character ULID", "/device_id"),
				),
			}, nil
		}
		other, err := h.isDeviceOwnedByOtherTenant(ctx, acct, deviceID)
		if err != nil {
			return gen.PinStorageObject500ApplicationProblemPlusJSONResponse{
				InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
					newProblem(ctx, http.StatusInternalServerError, httpx.CodeInternal, "storage lookup failed", ""),
				),
			}, nil
		}
		if other {
			return gen.PinStorageObject404ApplicationProblemPlusJSONResponse{
				NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(
					newProblem(ctx, http.StatusNotFound, httpx.CodeNotFound, "storage object not found", ""),
				),
			}, nil
		}
	}

	obj, err := h.findObjectForPinOrUnpin(ctx, acct, deviceID, sha)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return gen.PinStorageObject404ApplicationProblemPlusJSONResponse{
				NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(
					newProblem(ctx, http.StatusNotFound, httpx.CodeNotFound, "storage object not found", ""),
				),
			}, nil
		}
		return gen.PinStorageObject500ApplicationProblemPlusJSONResponse{
			InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
				newProblem(ctx, http.StatusInternalServerError, httpx.CodeInternal, "storage lookup failed", ""),
			),
		}, nil
	}

	if err := h.manager.Pin(ctx, obj.DeviceID, sha); err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return gen.PinStorageObject404ApplicationProblemPlusJSONResponse{
				NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(
					newProblem(ctx, http.StatusNotFound, httpx.CodeNotFound, "storage object not found", ""),
				),
			}, nil
		}
		return gen.PinStorageObject500ApplicationProblemPlusJSONResponse{
			InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
				newProblem(ctx, http.StatusInternalServerError, httpx.CodeInternal, "pin storage object failed", ""),
			),
		}, nil
	}
	obj.Pinned = true

	ver, commit, cc := responseHeaders()
	return gen.PinStorageObject200JSONResponse{
		Body: toGenStorageObject(obj),
		Headers: gen.PinStorageObject200ResponseHeaders{
			XHugoVersion: &ver,
			XHugoCommit:  &commit,
			CacheControl: &cc,
		},
	}, nil
}

// UnpinStorageObject implements POST /api/v1/storage/objects/{sha}/unpin.
func (h *Handler) UnpinStorageObject(ctx context.Context, req gen.UnpinStorageObjectRequestObject) (gen.UnpinStorageObjectResponseObject, error) {
	ctx, acct, err := resolveAccountContext(ctx)
	if err != nil {
		return gen.UnpinStorageObject401ApplicationProblemPlusJSONResponse{
			UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(
				newProblem(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "authentication required", ""),
			),
		}, nil
	}
	sha := strings.ToLower(strings.TrimSpace(req.Sha))
	if !isHexSHA256(sha) {
		return gen.UnpinStorageObject422ApplicationProblemPlusJSONResponse{
			ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(
				newProblem(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "sha must be a 64-character lowercase hex SHA-256 digest", "/path/sha"),
			),
		}, nil
	}

	var deviceID string
	if req.Body != nil && req.Body.DeviceId != nil && strings.TrimSpace(*req.Body.DeviceId) != "" {
		deviceID = strings.TrimSpace(*req.Body.DeviceId)
		if !isValidULID(deviceID) {
			return gen.UnpinStorageObject422ApplicationProblemPlusJSONResponse{
				ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(
					newProblem(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "device_id must be a 26-character ULID", "/device_id"),
				),
			}, nil
		}
		other, err := h.isDeviceOwnedByOtherTenant(ctx, acct, deviceID)
		if err != nil {
			return gen.UnpinStorageObject500ApplicationProblemPlusJSONResponse{
				InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
					newProblem(ctx, http.StatusInternalServerError, httpx.CodeInternal, "storage lookup failed", ""),
				),
			}, nil
		}
		if other {
			return gen.UnpinStorageObject404ApplicationProblemPlusJSONResponse{
				NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(
					newProblem(ctx, http.StatusNotFound, httpx.CodeNotFound, "storage object not found", ""),
				),
			}, nil
		}
	}

	obj, err := h.findObjectForPinOrUnpin(ctx, acct, deviceID, sha)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return gen.UnpinStorageObject404ApplicationProblemPlusJSONResponse{
				NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(
					newProblem(ctx, http.StatusNotFound, httpx.CodeNotFound, "storage object not found", ""),
				),
			}, nil
		}
		return gen.UnpinStorageObject500ApplicationProblemPlusJSONResponse{
			InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
				newProblem(ctx, http.StatusInternalServerError, httpx.CodeInternal, "storage lookup failed", ""),
			),
		}, nil
	}

	if err := h.manager.Unpin(ctx, obj.DeviceID, sha); err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return gen.UnpinStorageObject404ApplicationProblemPlusJSONResponse{
				NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(
					newProblem(ctx, http.StatusNotFound, httpx.CodeNotFound, "storage object not found", ""),
				),
			}, nil
		}
		return gen.UnpinStorageObject500ApplicationProblemPlusJSONResponse{
			InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
				newProblem(ctx, http.StatusInternalServerError, httpx.CodeInternal, "unpin storage object failed", ""),
			),
		}, nil
	}
	obj.Pinned = false

	ver, commit, cc := responseHeaders()
	return gen.UnpinStorageObject200JSONResponse{
		Body: toGenStorageObject(obj),
		Headers: gen.UnpinStorageObject200ResponseHeaders{
			XHugoVersion: &ver,
			XHugoCommit:  &commit,
			CacheControl: &cc,
		},
	}, nil
}

// ClearLocalCache implements POST /api/v1/storage/cache/clear.
func (h *Handler) ClearLocalCache(ctx context.Context, req gen.ClearLocalCacheRequestObject) (gen.ClearLocalCacheResponseObject, error) {
	ctx, acct, err := resolveAccountContext(ctx)
	if err != nil {
		return gen.ClearLocalCache401ApplicationProblemPlusJSONResponse{
			UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(
				newProblem(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "authentication required", ""),
			),
		}, nil
	}

	var deviceID string
	var categories []prodcap.StorageCategory
	if req.Body != nil {
		if req.Body.DeviceId != nil && strings.TrimSpace(*req.Body.DeviceId) != "" {
			deviceID = strings.TrimSpace(*req.Body.DeviceId)
			if !isValidULID(deviceID) {
				return gen.ClearLocalCache422ApplicationProblemPlusJSONResponse{
					ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(
						newProblem(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "device_id must be a 26-character ULID", "/device_id"),
					),
				}, nil
			}
		}
		if req.Body.Categories != nil {
			for _, raw := range *req.Body.Categories {
				cat := prodcap.StorageCategory(strings.TrimSpace(raw))
				if err := cachemanager.ValidateCategory(cat); err != nil {
					return gen.ClearLocalCache422ApplicationProblemPlusJSONResponse{
						ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(
							newProblem(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, err.Error(), "/categories"),
						),
					}, nil
				}
				categories = append(categories, cat)
			}
		}
	}

	if deviceID != "" {
		other, err := h.isDeviceOwnedByOtherTenant(ctx, acct, deviceID)
		if err != nil {
			return gen.ClearLocalCache500ApplicationProblemPlusJSONResponse{
				InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
					newProblem(ctx, http.StatusInternalServerError, httpx.CodeInternal, "storage lookup failed", ""),
				),
			}, nil
		}
		if other {
			return gen.ClearLocalCache404ApplicationProblemPlusJSONResponse{
				NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(
					newProblem(ctx, http.StatusNotFound, httpx.CodeNotFound, "device not found", ""),
				),
			}, nil
		}
	} else {
		resolved, err := h.resolveDefaultDeviceID(ctx, acct)
		if err != nil {
			return gen.ClearLocalCache500ApplicationProblemPlusJSONResponse{
				InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
					newProblem(ctx, http.StatusInternalServerError, httpx.CodeInternal, "storage lookup failed", ""),
				),
			}, nil
		}
		deviceID = resolved
	}

	res, err := h.manager.ClearCache(ctx, deviceID, categories)
	if err != nil {
		if errors.Is(err, prodcap.ErrProtectedCategory) || errors.Is(err, ports.ErrInvalidInput) {
			return gen.ClearLocalCache422ApplicationProblemPlusJSONResponse{
				ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(
					newProblem(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, err.Error(), "/categories"),
				),
			}, nil
		}
		return gen.ClearLocalCache500ApplicationProblemPlusJSONResponse{
			InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
				newProblem(ctx, http.StatusInternalServerError, httpx.CodeInternal, "clear local cache failed", ""),
			),
		}, nil
	}

	ver, commit, cc := responseHeaders()
	return gen.ClearLocalCache200JSONResponse{
		Body: gen.ClearLocalCacheResult{
			DeviceId:                  res.DeviceID,
			EvictedCount:              int64(res.EvictedCount),
			FreedBytes:                res.FreedBytes,
			RemainingBytes:            res.RemainingBytes,
			SkippedPinned:             int64(res.SkippedPinned),
			SkippedUnsynced:           int64(res.SkippedUnsynced),
			ProtectedAuthProfilesKept: res.ProtectedAuthProfilesKept,
		},
		Headers: gen.ClearLocalCache200ResponseHeaders{
			XHugoVersion: &ver,
			XHugoCommit:  &commit,
			CacheControl: &cc,
		},
	}, nil
}

func toGenStorageObject(o prodcap.StorageObject) gen.StorageObject {
	return gen.StorageObject{
		Id:             o.ID,
		DeviceId:       o.DeviceID,
		BlobSha:        o.BlobSHA,
		Category:       gen.StorageCategory(o.Category),
		Tier:           gen.StorageTier(o.Tier),
		SizeBytes:      o.SizeBytes,
		Pinned:         o.Pinned,
		CloudSynced:    o.CloudSynced,
		LastAccessedAt: o.LastAccessedAt.UTC(),
	}
}

// --- Chi strict server adapter and ServerInterface composition ---

type strictAdapter struct {
	gen.StrictServerInterface
	h *Handler
}

func (s *strictAdapter) GetStorageSummary(ctx context.Context, req gen.GetStorageSummaryRequestObject) (gen.GetStorageSummaryResponseObject, error) {
	return s.h.GetStorageSummary(ctx, req)
}

func (s *strictAdapter) ListStorageObjects(ctx context.Context, req gen.ListStorageObjectsRequestObject) (gen.ListStorageObjectsResponseObject, error) {
	return s.h.ListStorageObjects(ctx, req)
}

func (s *strictAdapter) PutStoragePolicy(ctx context.Context, req gen.PutStoragePolicyRequestObject) (gen.PutStoragePolicyResponseObject, error) {
	return s.h.PutStoragePolicy(ctx, req)
}

func (s *strictAdapter) PinStorageObject(ctx context.Context, req gen.PinStorageObjectRequestObject) (gen.PinStorageObjectResponseObject, error) {
	return s.h.PinStorageObject(ctx, req)
}

func (s *strictAdapter) UnpinStorageObject(ctx context.Context, req gen.UnpinStorageObjectRequestObject) (gen.UnpinStorageObjectResponseObject, error) {
	return s.h.UnpinStorageObject(ctx, req)
}

func (s *strictAdapter) ClearLocalCache(ctx context.Context, req gen.ClearLocalCacheRequestObject) (gen.ClearLocalCacheResponseObject, error) {
	return s.h.ClearLocalCache(ctx, req)
}

type storageServer struct {
	gen.ServerInterface
	handler *Handler
	strict  gen.ServerInterface
	base    gen.ServerInterface
	app     *cloudapp.App
	once    sync.Once
}

// WrapServer composes the 6 Storage API Chi strict handlers over base,
// preserving all other operations served by base (such as blobs) and enforcing
// Idempotency-Key on mutating storage operations.
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newStorageServer(base, h, nil)
	s.resolve()
	return s
}

func newStorageServer(base gen.ServerInterface, h *Handler, a *cloudapp.App) *storageServer {
	if prev, ok := base.(*storageServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	strict := gen.NewStrictHandlerWithOptions(&strictAdapter{h: h}, nil, gen.StrictHTTPServerOptions{
		RequestErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		},
		ResponseErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			httpx.FromError(w, r, err)
		},
	})
	initial := base
	if initial == nil {
		initial = gen.Unimplemented{}
	}
	return &storageServer{
		ServerInterface: initial,
		handler:         h,
		strict:          strict,
		base:            base,
		app:             a,
	}
}

func (s *storageServer) resolve() {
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
		}
	})
}

func (s *storageServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *storageServer) withIdempotency(w http.ResponseWriter, r *http.Request, fn http.HandlerFunc) {
	if s.handler == nil || s.handler.idempotency == nil {
		fn(w, r)
		return
	}
	if ctx, _, err := resolveAccountContext(r.Context()); err == nil {
		r = r.WithContext(ctx)
	}
	s.handler.idempotency.Middleware(fn).ServeHTTP(w, r)
}

func (s *storageServer) GetStorageSummary(w http.ResponseWriter, r *http.Request, params gen.GetStorageSummaryParams) {
	s.strict.GetStorageSummary(w, r, params)
}

func (s *storageServer) ListStorageObjects(w http.ResponseWriter, r *http.Request, params gen.ListStorageObjectsParams) {
	s.strict.ListStorageObjects(w, r, params)
}

func (s *storageServer) PutStoragePolicy(w http.ResponseWriter, r *http.Request, params gen.PutStoragePolicyParams) {
	s.withIdempotency(w, r, func(w http.ResponseWriter, r *http.Request) {
		s.strict.PutStoragePolicy(w, r, params)
	})
}

func (s *storageServer) PinStorageObject(w http.ResponseWriter, r *http.Request, sha string, params gen.PinStorageObjectParams) {
	s.withIdempotency(w, r, func(w http.ResponseWriter, r *http.Request) {
		s.strict.PinStorageObject(w, r, sha, params)
	})
}

func (s *storageServer) UnpinStorageObject(w http.ResponseWriter, r *http.Request, sha string, params gen.UnpinStorageObjectParams) {
	s.withIdempotency(w, r, func(w http.ResponseWriter, r *http.Request) {
		s.strict.UnpinStorageObject(w, r, sha, params)
	})
}

func (s *storageServer) ClearLocalCache(w http.ResponseWriter, r *http.Request, params gen.ClearLocalCacheParams) {
	s.withIdempotency(w, r, func(w http.ResponseWriter, r *http.Request) {
		s.strict.ClearLocalCache(w, r, params)
	})
}

// --- Bounded in-memory fallback idempotency repository ---

type memoryIdempotencyRepo struct {
	mu         sync.Mutex
	maxEntries int
	order      []string
	byKey      map[string]httpx.IdempotencyRecord
}

func newMemoryIdempotencyRepo(maxEntries int) *memoryIdempotencyRepo {
	if maxEntries <= 0 {
		maxEntries = defaultMaxIdempotencyEntries
	}
	return &memoryIdempotencyRepo{
		maxEntries: maxEntries,
		byKey:      make(map[string]httpx.IdempotencyRecord),
	}
}

func (r *memoryIdempotencyRepo) Get(ctx context.Context, id string) (httpx.IdempotencyRecord, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return httpx.IdempotencyRecord{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, ok := r.byKey[acct+"\x00"+id]
	if !ok {
		return httpx.IdempotencyRecord{}, ports.ErrNotFound
	}
	return httpx.CloneIdempotencyRecord(rec), nil
}

func (r *memoryIdempotencyRepo) List(ctx context.Context, _ ports.ListOpts) (ports.Page[httpx.IdempotencyRecord], error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Page[httpx.IdempotencyRecord]{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var items []httpx.IdempotencyRecord
	prefix := acct + "\x00"
	for k, v := range r.byKey {
		if strings.HasPrefix(k, prefix) {
			items = append(items, httpx.CloneIdempotencyRecord(v))
		}
	}
	return ports.Page[httpx.IdempotencyRecord]{Items: items}, nil
}

func (r *memoryIdempotencyRepo) Put(ctx context.Context, rec httpx.IdempotencyRecord) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	k := acct + "\x00" + rec.ID
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.byKey[k]; !exists {
		for len(r.byKey) >= r.maxEntries && len(r.order) > 0 {
			oldest := r.order[0]
			r.order = r.order[1:]
			delete(r.byKey, oldest)
		}
		r.order = append(r.order, k)
	}
	r.byKey[k] = httpx.CloneIdempotencyRecord(rec)
	return nil
}

func (r *memoryIdempotencyRepo) Delete(ctx context.Context, id string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	k := acct + "\x00" + id
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.byKey[k]; !ok {
		return ports.ErrNotFound
	}
	delete(r.byKey, k)
	return nil
}

// --- Cloud & hugod wiring ---

type sqlDeviceLookup struct {
	db      *gorm.DB
	dialect storeprodcap.Dialect
}

func (l *sqlDeviceLookup) DeviceOwnedByOtherTenant(ctx context.Context, accountID, deviceID string) (bool, error) {
	if l == nil || l.db == nil {
		return false, nil
	}
	var count int64
	if err := l.db.WithContext(ctx).
		Table("devices").
		Where("id = ? AND account_id <> ?", deviceID, accountID).
		Count(&count).Error; err != nil {
		return false, nil
	}
	return count > 0, nil
}

func (l *sqlDeviceLookup) DefaultDeviceForAccount(ctx context.Context, accountID string) (string, error) {
	if l == nil || l.db == nil || strings.TrimSpace(accountID) == "" {
		return "", nil
	}
	var row struct {
		ID string `gorm:"column:id"`
	}
	query := func(tx *gorm.DB) error {
		return tx.Table("devices").
			Select("id").
			Where("account_id = ? AND revoked_at IS NULL", accountID).
			Order("id ASC").
			Limit(1).
			Take(&row).Error
	}
	var err error
	if l.dialect == storeprodcap.DialectPostgres {
		err = l.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if setErr := tx.Exec("SELECT set_config('app.account_id', ?, true)", accountID).Error; setErr != nil {
				return setErr
			}
			return query(tx)
		})
	} else {
		err = query(l.db.WithContext(ctx))
	}
	if err != nil {
		return "", nil
	}
	return strings.TrimSpace(row.ID), nil
}

// WireApp attaches the Storage API strict handlers to hugo-cloud's App,
// composing cleanly over any previously wired ServerInterface (such as blobs)
// and guaranteeing the embedded ServerInterface is never nil.
func WireApp(a *cloudapp.App) {
	if a == nil || a.Config.Role != cloudapp.RoleAPI || a.Repos == nil {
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

	prodDialect := storeprodcap.DialectPostgres
	if core.Dialect() == corestore.DialectSQLite {
		prodDialect = storeprodcap.DialectSQLite
	}

	prodStore, err := storeprodcap.NewFromGORM(core.DB(), prodDialect,
		storeprodcap.WithLogger(a.Logger),
		storeprodcap.WithClock(a.Clock),
	)
	if err != nil {
		if a.Logger != nil {
			a.Logger.Error("storage api wire failed", "event", LogEvent, "reason", "open_prodcap_store")
		}
		return
	}

	devLookup := &sqlDeviceLookup{db: core.DB(), dialect: prodDialect}

	mgr, err := cachemanager.New(cachemanager.Config{
		Store:  prodStore,
		IsHost: false,
		Clock:  a.Clock.Now,
		Logger: a.Logger,
	})
	if err != nil {
		if a.Logger != nil {
			a.Logger.Error("storage api wire failed", "event", LogEvent, "reason", "new_cache_manager")
		}
		return
	}
	h, err := NewHandler(Config{
		Manager:         mgr,
		DeviceLookup:    devLookup,
		IdempotencyRepo: a.Repos.Idempotency,
		Clock:           a.Clock,
		Logger:          a.Logger,
	})
	if err != nil {
		return
	}

	srv := newStorageServer(a.Server, h, a)
	if a.Server != nil || a.StrictServer != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
}

// WireHugod mounts the 6 Storage API operations onto a hugod App using the
// CacheManager registered by cachemanager.WireApp, enforcing localapi.Authorize
// (`storage:read`, `storage:write`, `storage:admin`) on tunnel and local
// requests without overwriting authenticated tenant contexts.
func WireHugod(a *botapp.App) error {
	if a == nil {
		return nil
	}
	mgr := cachemanager.FromApp(a)
	if mgr == nil {
		return nil
	}
	var devLookup DeviceLookup
	if mgr.Store() != nil && mgr.Store().DB() != nil {
		devLookup = &sqlDeviceLookup{db: mgr.Store().DB(), dialect: storeprodcap.DialectSQLite}
	}
	h, err := NewHandler(Config{
		Manager:      mgr,
		DeviceLookup: devLookup,
		Clock:        a.Clock,
		Logger:       a.Logger,
	})
	if err != nil {
		return err
	}

	sub := chi.NewRouter()
	gen.HandlerFromMux(WrapServer(gen.Unimplemented{}, h), sub)

	opAuthz := storageOperationAuthz()
	if a.Config.OpenAPISpec != nil {
		planned := gen.PlannedOperationsFromSpec(a.Config.OpenAPISpec)
		for k := range planned {
			delete(opAuthz, k)
		}
	}
	if len(opAuthz) > 0 {
		a.AddAPIMiddleware(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				rctx := chi.RouteContext(r.Context())
				if rctx != nil {
					key := gen.OperationKey{
						Method: strings.ToUpper(r.Method),
						Path:   rctx.RoutePattern(),
					}
					if act, ok := opAuthz[key]; ok {
						req := authorizeHugodStorageRequest(a, w, r, act)
						if req == nil {
							return
						}
						sub.ServeHTTP(w, req)
						return
					}
				}
				next.ServeHTTP(w, r)
			})
		})
	}
	return nil
}

func authorizeHugodStorageRequest(a *botapp.App, w http.ResponseWriter, r *http.Request, act string) *http.Request {
	localSrv := localapi.FromApp(a)
	if localSrv != nil {
		ident, err := localSrv.Authorize(r.Context(), "storage", act)
		if err != nil {
			writeHugodAuthError(w, r, err)
			return nil
		}
		if _, acctErr := ports.RequireAccount(r.Context()); acctErr != nil && strings.TrimSpace(ident.AccountID) != "" {
			r = r.WithContext(ports.WithAccount(r.Context(), strings.TrimSpace(ident.AccountID)))
		}
		return r
	}

	// No localapi.Server wired: fail closed on tunnel transport so unauthenticated
	// or spoofed tunnel headers are never trusted.
	if botapp.TransportFromContext(r.Context()) == botapp.TransportTunnel {
		writeHugodAuthError(w, r, localapi.ErrUnauthenticated)
		return nil
	}
	if _, acctErr := ports.RequireAccount(r.Context()); acctErr != nil {
		r = r.WithContext(ports.WithAccount(r.Context(), localapi.DefaultAccountID))
	}
	return r
}

func writeHugodAuthError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, localapi.ErrUnauthenticated):
		w.Header().Set("WWW-Authenticate", `Bearer realm="hugod"`)
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusUnauthorized),
			Status:  http.StatusUnauthorized,
			Code:    httpx.CodeInvalidCredentials,
			Detail:  "authentication required",
			TraceID: httpx.TraceIDFromContext(r.Context()),
		})
	case errors.Is(err, localapi.ErrForbidden):
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusForbidden),
			Status:  http.StatusForbidden,
			Code:    httpx.CodeForbidden,
			Detail:  "insufficient permissions",
			TraceID: httpx.TraceIDFromContext(r.Context()),
		})
	default:
		httpx.FromError(w, r, err)
	}
}

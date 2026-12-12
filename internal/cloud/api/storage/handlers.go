// Package storage implements HUGO's CR-009 Storage REST API Chi strict
// handlers (`getStorageSummary`, `listStorageObjects`, `putStoragePolicy`,
// `pinStorageObject`, `unpinStorageObject`, `clearLocalCache`) with Casbin
// authorization (`storage:read|write|admin`) and tenant isolation (CAP-STORAGE-CORE).
package storage

import (
	"context"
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

	// DefaultLocalAccountID is used by local-only hugod Unix socket requests
	// when no cloud session principal is present on the context.
	DefaultLocalAccountID = "01J0ACME000000000000000001"

	// DefaultLocalDeviceID is the fallback ULID when a tenant has no persisted
	// storage policy or objects yet and omits device_id.
	DefaultLocalDeviceID = "01J0DEV0000000000000000001"
)

// DeviceLookup optionally checks whether a device_id exists in the devices
// table for another tenant (satisfied by *devices.Store or a test double).
type DeviceLookup interface {
	DeviceOwnedByOtherTenant(ctx context.Context, accountID, deviceID string) (bool, error)
}

// Config configures the Storage API Handler.
type Config struct {
	Manager      *cachemanager.Manager
	DeviceLookup DeviceLookup
	Logger       *slog.Logger
}

// Handler implements the 6 Storage API operations matching gen.StrictServerInterface.
type Handler struct {
	manager      *cachemanager.Manager
	deviceLookup DeviceLookup
	logger       *slog.Logger
}

// NewHandler constructs a Storage API Handler.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.Manager == nil {
		return nil, fmt.Errorf("storage api: cache manager is required")
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Handler{
		manager:      cfg.Manager,
		deviceLookup: cfg.DeviceLookup,
		logger:       logger,
	}, nil
}

// Manager returns the underlying CacheManager.
func (h *Handler) Manager() *cachemanager.Manager { return h.manager }

// StorageOperationKeys returns the 6 HTTP route keys owned by this package.
func StorageOperationKeys() map[gen.OperationKey]struct{} {
	return map[gen.OperationKey]struct{}{
		{Method: http.MethodGet, Path: "/api/v1/storage/summary"}:              {},
		{Method: http.MethodGet, Path: "/api/v1/storage/objects"}:              {},
		{Method: http.MethodPut, Path: "/api/v1/storage/policy"}:               {},
		{Method: http.MethodPost, Path: "/api/v1/storage/objects/{sha}/pin"}:   {},
		{Method: http.MethodPost, Path: "/api/v1/storage/objects/{sha}/unpin"}: {},
		{Method: http.MethodPost, Path: "/api/v1/storage/cache/clear"}:         {},
	}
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
		resolved, err := h.manager.ResolveDefaultDeviceID(ctx)
		if err != nil {
			return gen.GetStorageSummary500ApplicationProblemPlusJSONResponse{
				InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
					newProblem(ctx, http.StatusInternalServerError, httpx.CodeInternal, "storage lookup failed", ""),
				),
			}, nil
		}
		if resolved == "" {
			resolved = DefaultLocalDeviceID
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
					newProblem(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, fmt.Sprintf("invalid tier %q", tier), "/query/tier"),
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

	obj, err := h.manager.FindObjectBySHA(ctx, deviceID, sha)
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

	obj, err := h.manager.FindObjectBySHA(ctx, deviceID, sha)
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
		resolved, err := h.manager.ResolveDefaultDeviceID(ctx)
		if err != nil {
			return gen.ClearLocalCache500ApplicationProblemPlusJSONResponse{
				InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
					newProblem(ctx, http.StatusInternalServerError, httpx.CodeInternal, "storage lookup failed", ""),
				),
			}, nil
		}
		if resolved == "" {
			resolved = DefaultLocalDeviceID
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
	strict gen.ServerInterface
	base   gen.ServerInterface
	app    *cloudapp.App
	once   sync.Once
}

// WrapServer composes the 6 Storage API Chi strict handlers over base,
// preserving all other operations served by base (such as blobs).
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
	return &storageServer{strict: strict, base: base, app: a}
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
		default:
			s.ServerInterface = gen.Unimplemented{}
		}
	})
}

func (s *storageServer) GetStorageSummary(w http.ResponseWriter, r *http.Request, params gen.GetStorageSummaryParams) {
	s.strict.GetStorageSummary(w, r, params)
}

func (s *storageServer) ListStorageObjects(w http.ResponseWriter, r *http.Request, params gen.ListStorageObjectsParams) {
	s.strict.ListStorageObjects(w, r, params)
}

func (s *storageServer) PutStoragePolicy(w http.ResponseWriter, r *http.Request, params gen.PutStoragePolicyParams) {
	s.strict.PutStoragePolicy(w, r, params)
}

func (s *storageServer) PinStorageObject(w http.ResponseWriter, r *http.Request, sha string, params gen.PinStorageObjectParams) {
	s.strict.PinStorageObject(w, r, sha, params)
}

func (s *storageServer) UnpinStorageObject(w http.ResponseWriter, r *http.Request, sha string, params gen.UnpinStorageObjectParams) {
	s.strict.UnpinStorageObject(w, r, sha, params)
}

func (s *storageServer) ClearLocalCache(w http.ResponseWriter, r *http.Request, params gen.ClearLocalCacheParams) {
	s.strict.ClearLocalCache(w, r, params)
}

// --- Cloud & hugod wiring ---

type sqlDeviceLookup struct {
	db *gorm.DB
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

// WireApp attaches the Storage API strict handlers to hugo-cloud's App,
// composing cleanly over any previously wired ServerInterface (such as blobs).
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

	devLookup := &sqlDeviceLookup{db: core.DB()}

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
		Manager:      mgr,
		DeviceLookup: devLookup,
		Logger:       a.Logger,
	})
	if err != nil {
		return
	}

	a.Server = newStorageServer(a.Server, h, a)
}

// WireHugod mounts the 6 Storage API operations onto a hugod App using the
// CacheManager registered by cachemanager.WireApp.
func WireHugod(a *botapp.App) error {
	if a == nil {
		return nil
	}
	mgr := cachemanager.FromApp(a)
	if mgr == nil {
		return nil
	}
	h, err := NewHandler(Config{
		Manager: mgr,
		Logger:  a.Logger,
	})
	if err != nil {
		return err
	}

	sub := chi.NewRouter()
	sub.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, acctErr := ports.RequireAccount(r.Context()); acctErr != nil {
				r = r.WithContext(ports.WithAccount(r.Context(), DefaultLocalAccountID))
			}
			next.ServeHTTP(w, r)
		})
	})
	gen.HandlerFromMux(WrapServer(gen.Unimplemented{}, h), sub)

	implemented := StorageOperationKeys()
	if a.Config.OpenAPISpec != nil {
		planned := gen.PlannedOperationsFromSpec(a.Config.OpenAPISpec)
		for k := range planned {
			delete(implemented, k)
		}
	}
	if len(implemented) > 0 {
		a.AddAPIMiddleware(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				rctx := chi.RouteContext(r.Context())
				if rctx != nil {
					key := gen.OperationKey{
						Method: strings.ToUpper(r.Method),
						Path:   rctx.RoutePattern(),
					}
					if _, ok := implemented[key]; ok {
						sub.ServeHTTP(w, r)
						return
					}
				}
				next.ServeHTTP(w, r)
			})
		})
	}
	return nil
}

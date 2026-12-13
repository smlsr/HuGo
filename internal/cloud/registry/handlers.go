package registry

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/plugins/bundle"
	"github.com/hugo-ai/hugo/internal/plugins/install"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// RepoNameDNS is the optional App.Repos lookup key allowing tests or custom
// cloud setups to inject a TXTResolver (such as *fake.MemoryDNSResolver).
const RepoNameDNS = "registry.dns"

// downloadURLSigner is optionally implemented by blob storage adapters (such
// as *gcs.Store) that issue short-lived pre-signed GET URLs.
type downloadURLSigner interface {
	SignedDownloadURL(ctx context.Context, sha256 string, ttl time.Duration) (ports.SignedURL, error)
}

// Config configures the plugin registry HTTP Handler.
type Config struct {
	// Publishers stores global publisher namespaces (required).
	Publishers PublisherStore

	// PublisherKeys stores global Ed25519 signing keys (required).
	PublisherKeys PublisherKeyStore

	// Plugins stores global registry_plugins metadata (required).
	Plugins RegistryPluginStore

	// Versions stores global registry_versions metadata (required).
	Versions RegistryVersionStore

	// Blobs stores content-addressed `.hugoplugin` tar.zst archives (required).
	Blobs ports.Blobs

	// Tx optionally wraps plugin + version publish writes in one DB transaction.
	Tx ports.Tx

	// Bus optionally publishes `plugin.revoked` AsyncAPI events on revocation.
	Bus ports.Bus

	// DNS resolves TXT records for publisher domain verification
	// (`_hugo-publisher.<domain>`). Defaults to standard library net.DefaultResolver.
	DNS TXTResolver

	// Enforcer optionally evaluates platform-level Casbin decisions
	// (`(*, registry, admin)`) for featured/first_party publishing and cross-tenant
	// operator administration — never role checks in code.
	Enforcer *authzenforcer.Enforcer

	// Auditor optionally records cross-tenant 404 refusal audit events without
	// logging target tenant/resource names or caller emails.
	Auditor authzenforcer.AuditRecorder

	// IdempotencyRepo optionally persists Idempotency-Key records across
	// mutations. When nil, a bounded in-memory tenant-scoped store is used.
	IdempotencyRepo ports.Repo[httpx.IdempotencyRecord]

	// IdempotencyTTL overrides httpx.DefaultIdempotencyTTL (24h) when positive.
	IdempotencyTTL time.Duration

	// DownloadTTL overrides DefaultDownloadTTL (5m) when positive.
	DownloadTTL time.Duration

	// DownloadSigner optionally overrides signed GET URL issuance when Blobs
	// does not itself implement SignedDownloadURL.
	DownloadSigner func(ctx context.Context, accountID, sha256 string, ttl time.Duration) (ports.SignedURL, error)

	// ValidateOpts appends optional bundle.ValidateOption values used when
	// validating published bundles (for example a deterministic test DNS resolver).
	ValidateOpts []bundle.ValidateOption

	// Clock supplies deterministic UTC timestamps. Defaults to ports.RealClock{}.
	Clock ports.Clock

	// Logger receives structured `plg.plg_registry_api` events without secrets,
	// tokens, private keys, or emails on auth refusal.
	Logger *slog.Logger
}

// Handler serves all 8 OpenAPI plugin registry operations using generated
// `api/gen` types.
type Handler struct {
	publishers     PublisherStore
	publisherKeys  PublisherKeyStore
	plugins        RegistryPluginStore
	versions       RegistryVersionStore
	blobs          ports.Blobs
	tx             ports.Tx
	bus            ports.Bus
	dns            TXTResolver
	enforcer       *authzenforcer.Enforcer
	auditor        authzenforcer.AuditRecorder
	idempotency    *httpx.IdempotencyMiddleware
	downloadTTL    time.Duration
	downloadSigner func(ctx context.Context, accountID, sha256 string, ttl time.Duration) (ports.SignedURL, error)
	validateOpts   []bundle.ValidateOption
	clock          ports.Clock
	logger         *slog.Logger
	publishMu      sync.Mutex
}

// NewHandler validates cfg and returns a ready-to-use plugin registry Handler.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.Publishers == nil {
		return nil, fmt.Errorf("%w: publishers repository is required", ports.ErrInvalidInput)
	}
	if cfg.PublisherKeys == nil {
		return nil, fmt.Errorf("%w: publisher_keys repository is required", ports.ErrInvalidInput)
	}
	if cfg.Plugins == nil {
		return nil, fmt.Errorf("%w: registry_plugins repository is required", ports.ErrInvalidInput)
	}
	if cfg.Versions == nil {
		return nil, fmt.Errorf("%w: registry_versions repository is required", ports.ErrInvalidInput)
	}
	if cfg.Blobs == nil {
		return nil, fmt.Errorf("%w: blobs store is required", ports.ErrInvalidInput)
	}

	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	dns := cfg.DNS
	if dns == nil {
		dns = netTXTResolver{}
	}
	downloadTTL := cfg.DownloadTTL
	if downloadTTL <= 0 {
		downloadTTL = DefaultDownloadTTL
	}
	hasDownloadSigner := cfg.DownloadSigner != nil
	if !hasDownloadSigner {
		_, hasDownloadSigner = cfg.Blobs.(downloadURLSigner)
	}
	idemTTL := computeRegistryIdempotencyTTL(cfg.IdempotencyTTL, downloadTTL, hasDownloadSigner)
	idemRepo := cfg.IdempotencyRepo
	if idemRepo == nil {
		idemRepo = newMemoryIdempotencyRepo(clk, maxIdempotencyEntries)
	}

	idemMW := httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
		Repo:         &nonTransientIdempotencyRepo{inner: idemRepo},
		Clock:        clk,
		TTL:          idemTTL,
		MaxBodyBytes: maxPublishBodyBytes, // accommodates base64-encoded archives up to 20 MiB
	})

	return &Handler{
		publishers:     cfg.Publishers,
		publisherKeys:  cfg.PublisherKeys,
		plugins:        cfg.Plugins,
		versions:       cfg.Versions,
		blobs:          cfg.Blobs,
		tx:             cfg.Tx,
		bus:            cfg.Bus,
		dns:            dns,
		enforcer:       cfg.Enforcer,
		auditor:        cfg.Auditor,
		idempotency:    idemMW,
		downloadTTL:    downloadTTL,
		downloadSigner: cfg.DownloadSigner,
		validateOpts:   slices.Clone(cfg.ValidateOpts),
		clock:          clk,
		logger:         logger,
	}, nil
}

// SearchRegistry handles `GET /api/v1/registry/plugins`
// (`operationId: searchRegistry`, `x-authz: {obj: registry, act: read}`).
func (h *Handler) SearchRegistry(w http.ResponseWriter, r *http.Request, params gen.SearchRegistryParams) {
	ctx, acct, principal, ok := resolveCallerContext(r)
	if !ok {
		httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, authzenforcer.ErrUnauthenticated)
		return
	}

	pageParams, err := httpx.ParsePageParams(r)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	query := ""
	if params.Q != nil {
		query = strings.ToLower(strings.TrimSpace(*params.Q))
	}
	keywordFilter := ""
	if params.Keyword != nil {
		keywordFilter = strings.ToLower(strings.TrimSpace(*params.Keyword))
	}

	listingFilter := ""
	if params.Listing != nil && strings.TrimSpace(string(*params.Listing)) != "" {
		lf, ok := normalizeListing(string(*params.Listing))
		if !ok {
			httpx.FromError(w, r, &httpx.FieldError{
				Field:   "/query/listing",
				Message: "listing must be one of first_party, featured, community, private",
			})
			return
		}
		listingFilter = string(lf)
	}

	pubFilterID := ""
	pubFilterUnmatched := false
	if params.Publisher != nil && strings.TrimSpace(*params.Publisher) != "" {
		rawPub := strings.TrimSpace(*params.Publisher)
		if isValidULID(rawPub) {
			pubFilterID = rawPub
		} else {
			ns := strings.ToLower(rawPub)
			if p, pErr := h.publishers.GetByNamespace(ctx, ns); pErr == nil {
				pubFilterID = p.ID
			} else if errors.Is(pErr, ports.ErrNotFound) {
				pubFilterUnmatched = true
			} else {
				h.logEvent(ctx, slog.LevelError, acct, "search_publisher_lookup_failed")
				httpx.FromError(w, r, pErr)
				return
			}
		}
	}

	isPlatform, pErr := h.isPlatformAdmin(ctx, principal)
	if pErr != nil {
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
		return
	}

	var out gen.SearchRegistry200JSONResponse
	out.Body.Items = make([]gen.RegistryPlugin, 0)

	if pubFilterUnmatched {
		h.logEvent(ctx, slog.LevelInfo, acct, "search_ok")
		buildinfo.WriteHealthHeader(w)
		_ = httpx.WriteJSON(w, http.StatusOK, out.Body)
		return
	}

	pubCache := make(map[string]mcpskills.Publisher)
	lookupPub := func(pubID string) (mcpskills.Publisher, bool, error) {
		if p, ok := pubCache[pubID]; ok {
			return p, true, nil
		}
		p, err := h.publishers.Get(ctx, pubID)
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				return mcpskills.Publisher{}, false, nil
			}
			return mcpskills.Publisher{}, false, err
		}
		pubCache[pubID] = p
		return p, true, nil
	}

	dbFilter := make(map[string]string)
	if pubFilterID != "" {
		dbFilter["publisher_id"] = pubFilterID
	}
	if listingFilter != "" {
		dbFilter["listing"] = listingFilter
	}

	limit := pageParams.Limit
	dbCursor := pageParams.Cursor
	seenCursors := make(map[string]struct{})
	matchedPlugins := make([]mcpskills.RegistryPlugin, 0, limit+1)

	for len(matchedPlugins) <= limit {
		page, err := h.plugins.List(ctx, ports.ListOpts{
			Cursor: dbCursor,
			Limit:  ports.MaxPageLimit,
			Filter: dbFilter,
		})
		if err != nil {
			h.logEvent(ctx, slog.LevelError, acct, "search_list_failed")
			httpx.FromError(w, r, err)
			return
		}
		for _, item := range page.Items {
			pub, ok, err := lookupPub(item.PublisherID)
			if err != nil {
				h.logEvent(ctx, slog.LevelError, acct, "search_publisher_lookup_failed")
				httpx.FromError(w, r, err)
				return
			}
			if !ok {
				continue
			}
			if !canViewPlugin(item, pub, acct, isPlatform) {
				continue
			}
			if !matchesPluginFilters(item, pub, query, keywordFilter) {
				continue
			}
			matchedPlugins = append(matchedPlugins, item)
			if len(matchedPlugins) > limit {
				break
			}
		}
		if len(matchedPlugins) > limit || page.NextCursor == "" {
			break
		}
		if _, dup := seenCursors[page.NextCursor]; dup {
			break
		}
		seenCursors[page.NextCursor] = struct{}{}
		dbCursor = page.NextCursor
	}

	nextCursor := ""
	if len(matchedPlugins) > limit {
		matchedPlugins = matchedPlugins[:limit]
		nextCursor = httpx.EncodeCursor(matchedPlugins[limit-1].Name)
	}

	items := make([]gen.RegistryPlugin, 0, len(matchedPlugins))
	for _, plg := range matchedPlugins {
		pub := pubCache[plg.PublisherID]
		vers, err := h.listAllVersions(ctx, plg.Name)
		if err != nil {
			h.logEvent(ctx, slog.LevelError, acct, "search_versions_lookup_failed")
			httpx.FromError(w, r, err)
			return
		}
		items = append(items, h.buildPluginResponse(ctx, plg, pub, vers, false))
	}

	out.Body.Items = items
	if nextCursor != "" {
		nc := nextCursor
		out.Body.NextCursor = &nc
		httpx.WriteNextLink(w, r, nextCursor)
	}

	h.logEvent(ctx, slog.LevelInfo, acct, "search_ok")
	buildinfo.WriteHealthHeader(w)
	_ = httpx.WriteJSON(w, http.StatusOK, out.Body)
}

// GetRegistryPlugin handles `GET /api/v1/registry/plugins/{name}`
// (`operationId: getRegistryPlugin`, `x-authz: {obj: registry, act: read}`).
func (h *Handler) GetRegistryPlugin(w http.ResponseWriter, r *http.Request, name string) {
	ctx, acct, principal, ok := resolveCallerContext(r)
	if !ok {
		httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, authzenforcer.ErrUnauthenticated)
		return
	}

	isPlatform, pErr := h.isPlatformAdmin(ctx, principal)
	if pErr != nil {
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
		return
	}

	plg, pub, err := h.resolvePluginForRead(ctx, name, acct, isPlatform)
	if err != nil {
		if errors.Is(err, errCrossTenantPlugin) {
			h.logEvent(ctx, slog.LevelInfo, acct, "cross_tenant_plugin_not_found")
			authzenforcer.RejectCrossTenant(w, r, principal, "registry", "read", h.auditor, h.enforcer, h.logger)
			return
		}
		if errors.Is(err, ports.ErrNotFound) {
			h.logEvent(ctx, slog.LevelInfo, acct, "plugin_not_found")
			httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("registry plugin not found"))
			return
		}
		h.logEvent(ctx, slog.LevelError, acct, "plugin_lookup_failed")
		httpx.FromError(w, r, err)
		return
	}

	vers, err := h.listAllVersions(ctx, plg.Name)
	if err != nil {
		h.logEvent(ctx, slog.LevelError, acct, "plugin_versions_lookup_failed")
		httpx.FromError(w, r, err)
		return
	}

	resp := h.buildPluginResponse(ctx, plg, pub, vers, true)
	h.logEvent(ctx, slog.LevelInfo, acct, "get_plugin_ok")
	buildinfo.WriteHealthHeader(w)
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

// ListRegistryVersions handles `GET /api/v1/registry/plugins/{name}/versions`
// (`operationId: listRegistryVersions`, `x-authz: {obj: registry, act: read}`).
func (h *Handler) ListRegistryVersions(w http.ResponseWriter, r *http.Request, name string, params gen.ListRegistryVersionsParams) {
	ctx, acct, principal, ok := resolveCallerContext(r)
	if !ok {
		httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, authzenforcer.ErrUnauthenticated)
		return
	}

	pageParams, err := httpx.ParsePageParams(r)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	isPlatform, pErr := h.isPlatformAdmin(ctx, principal)
	if pErr != nil {
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
		return
	}

	plg, pub, err := h.resolvePluginForRead(ctx, name, acct, isPlatform)
	if err != nil {
		if errors.Is(err, errCrossTenantPlugin) {
			h.logEvent(ctx, slog.LevelInfo, acct, "cross_tenant_versions_not_found")
			authzenforcer.RejectCrossTenant(w, r, principal, "registry", "read", h.auditor, h.enforcer, h.logger)
			return
		}
		if errors.Is(err, ports.ErrNotFound) {
			h.logEvent(ctx, slog.LevelInfo, acct, "plugin_not_found")
			httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("registry plugin not found"))
			return
		}
		h.logEvent(ctx, slog.LevelError, acct, "plugin_lookup_failed")
		httpx.FromError(w, r, err)
		return
	}

	filter := make(map[string]string)
	if params.IncludeRevoked != nil && !*params.IncludeRevoked {
		filter["revoked"] = "false"
	}

	page, err := h.versions.ListByPlugin(ctx, plg.Name, pageParams.ListOpts(filter))
	if err != nil {
		h.logEvent(ctx, slog.LevelError, acct, "versions_list_failed")
		httpx.FromError(w, r, err)
		return
	}

	items := make([]gen.RegistryPlugin, 0, len(page.Items))
	for _, rv := range page.Items {
		items = append(items, h.buildVersionResponse(ctx, plg, pub, rv, "", ""))
	}

	var out gen.ListRegistryVersions200JSONResponse
	out.Body.Items = items
	if page.NextCursor != "" {
		nc := page.NextCursor
		out.Body.NextCursor = &nc
		httpx.WriteNextLink(w, r, page.NextCursor)
	}

	h.logEvent(ctx, slog.LevelInfo, acct, "list_versions_ok")
	buildinfo.WriteHealthHeader(w)
	_ = httpx.WriteJSON(w, http.StatusOK, out.Body)
}

// PublishPlugin handles `POST /api/v1/registry/publish`
// (`operationId: publishPlugin`, `x-authz: {obj: registry, act: write}`).
//
// Validates the `.hugoplugin` bundle, verifies the Ed25519 signature against
// the publisher's active signing keys (returning 422 bad_signature on mismatch
// without writing blobs or metadata), stores the archive by SHA-256 digest in
// ports.Blobs, and atomically records registry_plugins + registry_versions.
func (h *Handler) PublishPlugin(w http.ResponseWriter, r *http.Request, params gen.PublishPluginParams) {
	ctx, acct, principal, ok := resolveCallerContext(r)
	if !ok {
		httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, authzenforcer.ErrUnauthenticated)
		return
	}
	h.withIdempotency(w, r, ctx, acct, params.IdempotencyKey, func(w http.ResponseWriter, r *http.Request) {
		h.servePublishPlugin(w, r, r.Context(), acct, principal)
	})
}

func (h *Handler) servePublishPlugin(
	w http.ResponseWriter,
	r *http.Request,
	ctx context.Context,
	acct string,
	principal authzenforcer.Principal,
) {
	var body gen.PublishPluginJSONRequestBody
	if err := decodeStrictJSON(http.MaxBytesReader(w, r.Body, maxPublishBodyBytes), &body); err != nil {
		if httpx.IsBodyTooLarge(err) {
			httpx.FromError(w, r, err)
			return
		}
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("invalid JSON request body"))
		return
	}
	if body == nil {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/bundle", Message: "bundle or blob_sha is required"})
		return
	}

	// Resolve target publisher owned by caller's account BEFORE validating
	// payload/signature so cross-tenant namespace/publisher targets fail closed
	// with 404 without leaking existence or publisher key state.
	pub, ok := h.resolvePublishTarget(w, r, ctx, acct, principal, body)
	if !ok {
		return
	}

	rawSig, hasSig, err := optStringField(body, "signature")
	if err != nil {
		h.logEvent(ctx, slog.LevelInfo, acct, "publish_bad_signature")
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeBadSignature, httpx.Problem{
			Status:  http.StatusUnprocessableEntity,
			Code:    httpx.CodeBadSignature,
			Detail:  "signature must be a string",
			Pointer: "/signature",
		})
		return
	}
	rawSigB64, hasSigB64, err := optStringField(body, "signature_base64")
	if err != nil {
		h.logEvent(ctx, slog.LevelInfo, acct, "publish_bad_signature")
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeBadSignature, httpx.Problem{
			Status:  http.StatusUnprocessableEntity,
			Code:    httpx.CodeBadSignature,
			Detail:  "signature_base64 must be a string",
			Pointer: "/signature_base64",
		})
		return
	}
	rawSig = strings.TrimSpace(rawSig)
	rawSigB64 = strings.TrimSpace(rawSigB64)
	if hasSig && hasSigB64 && rawSig != "" && rawSigB64 != "" && rawSig != rawSigB64 {
		h.logEvent(ctx, slog.LevelInfo, acct, "publish_bad_signature")
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeBadSignature, httpx.Problem{
			Status:  http.StatusUnprocessableEntity,
			Code:    httpx.CodeBadSignature,
			Detail:  "signature and signature_base64 must match when both are provided",
			Pointer: "/signature",
		})
		return
	}
	if rawSig == "" {
		rawSig = rawSigB64
	}
	if rawSig == "" {
		if envObj, ok := body["signature_envelope"]; ok && envObj != nil {
			if encoded, mErr := json.Marshal(envObj); mErr == nil {
				rawSig = string(encoded)
			}
		}
	}
	if rawSig == "" {
		h.logEvent(ctx, slog.LevelInfo, acct, "publish_bad_signature")
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeBadSignature, httpx.Problem{
			Status:  http.StatusUnprocessableEntity,
			Code:    httpx.CodeBadSignature,
			Detail:  "a valid Ed25519 signature over the bundle digest is required",
			Pointer: "/signature",
		})
		return
	}
	sigBytes, envDigest, sigErr := parseSignatureAndEnvelopeDigest(rawSig)
	if sigErr != nil {
		h.logEvent(ctx, slog.LevelInfo, acct, "publish_bad_signature")
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeBadSignature, httpx.Problem{
			Status:  http.StatusUnprocessableEntity,
			Code:    httpx.CodeBadSignature,
			Detail:  "invalid Ed25519 signature encoding",
			Pointer: "/signature",
		})
		return
	}

	listing := string(gen.RegistryListingCommunity)
	listingSpecified := false
	if rawListing, hasListing, lErr := optStringField(body, "listing"); lErr != nil {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/listing", Message: "listing must be a string"})
		return
	} else if hasListing && strings.TrimSpace(rawListing) != "" {
		parsedListing, ok := normalizePublishListing(rawListing)
		if !ok {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/listing", Message: "listing must be one of first_party, featured, community, private, public, unlisted"})
			return
		}
		listing = string(parsedListing)
		listingSpecified = true
	}

	if listing == string(gen.RegistryListingFirstParty) || listing == string(gen.RegistryListingFeatured) {
		allowed, pErr := h.isPlatformAdmin(ctx, principal)
		if pErr != nil {
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
			return
		}
		if !allowed {
			h.logEvent(ctx, slog.LevelInfo, acct, "publish_listing_forbidden")
			httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("platform registry admin authorization is required for curated listings"))
			return
		}
	}

	var priceMicros int64
	if pm, hasPM, pErr := optInt64Field(body, "price_micros"); pErr != nil {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/price_micros", Message: "price_micros must be an integer >= 0"})
		return
	} else if hasPM {
		if pm < 0 {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/price_micros", Message: "price_micros must be >= 0"})
			return
		}
		priceMicros = pm
	}

	var customDesc *string
	if rawDesc, hasDesc, dErr := optStringField(body, "description"); dErr != nil {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/description", Message: "description must be a string"})
		return
	} else if hasDesc {
		trimmed := strings.TrimSpace(rawDesc)
		if utf8.RuneCountInString(trimmed) > maxDescriptionRunes {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/description", Message: "description exceeds maximum length"})
			return
		}
		customDesc = &trimmed
	}

	customKeywords, hasCustomKeywords, kwErr := optStringSliceField(body, "keywords")
	if kwErr != nil {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/keywords", Message: "keywords must be an array of strings"})
		return
	}

	rawBundle, _, bErr := optStringField(body, "bundle")
	if bErr != nil {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/bundle", Message: "bundle must be a base64 string"})
		return
	}
	rawBundleB64, _, b64Err := optStringField(body, "bundle_base64")
	if b64Err != nil {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/bundle_base64", Message: "bundle_base64 must be a base64 string"})
		return
	}
	rawBlobSHA, _, shaErr := optStringField(body, "blob_sha")
	if shaErr != nil {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/blob_sha", Message: "blob_sha must be a 64-character lowercase hex sha256"})
		return
	}
	rawBundle = strings.TrimSpace(rawBundle)
	rawBundleB64 = strings.TrimSpace(rawBundleB64)
	rawBlobSHA = strings.TrimSpace(rawBlobSHA)
	if rawBundle != "" && rawBundleB64 != "" && rawBundle != rawBundleB64 {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/bundle", Message: "bundle and bundle_base64 must match when both are provided"})
		return
	}
	inlineBundle := rawBundle
	if inlineBundle == "" {
		inlineBundle = rawBundleB64
	}
	if inlineBundle == "" && rawBlobSHA == "" {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/bundle", Message: "bundle, bundle_base64, or blob_sha is required"})
		return
	}
	if rawBlobSHA != "" && !ports.IsValidSHA256(rawBlobSHA) {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/blob_sha", Message: "blob_sha must be a 64-character lowercase hex sha256"})
		return
	}

	pubBlobCtx := ports.WithAccount(ctx, pub.AccountID)

	var (
		archiveBytes []byte
		fromInline   bool
	)
	if inlineBundle != "" {
		decoded, decErr := decodeBase64Bounded(inlineBundle, bundle.MaxCompressedArchiveBytes)
		if decErr != nil {
			if errors.Is(decErr, errArchiveTooLarge) {
				httpx.ErrorContext(w, ctx, http.StatusRequestEntityTooLarge, httpx.CodePayloadTooLarge, errors.New("plugin bundle exceeds 20 MiB limit"))
				return
			}
			httpx.FromError(w, r, &httpx.FieldError{Field: "/bundle", Message: "bundle must be valid base64"})
			return
		}
		archiveBytes = decoded
		fromInline = true
	} else {
		rc, _, gErr := h.blobs.Get(pubBlobCtx, rawBlobSHA)
		if gErr != nil {
			if errors.Is(gErr, ports.ErrNotFound) {
				httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("referenced bundle blob not found"))
				return
			}
			httpx.FromError(w, r, gErr)
			return
		}
		data, rErr := io.ReadAll(io.LimitReader(rc, bundle.MaxCompressedArchiveBytes+1))
		_ = rc.Close()
		if rErr != nil {
			httpx.FromError(w, r, rErr)
			return
		}
		if int64(len(data)) > bundle.MaxCompressedArchiveBytes {
			httpx.ErrorContext(w, ctx, http.StatusRequestEntityTooLarge, httpx.CodePayloadTooLarge, errors.New("plugin bundle exceeds 20 MiB limit"))
			return
		}
		archiveBytes = data
	}

	sum := sha256.Sum256(archiveBytes)
	archiveSHA := hex.EncodeToString(sum[:])
	if rawBlobSHA != "" && rawBlobSHA != archiveSHA {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/blob_sha", Message: "blob_sha does not match bundle archive sha256"})
		return
	}

	// Read and validate the `.hugoplugin` bundle archive before persisting anything.
	b, readErr := bundle.ReadTarZst(bytes.NewReader(archiveBytes),
		bundle.WithReadContext(ctx),
		bundle.WithReadLogger(h.logger),
		bundle.WithReadLogContext(acct, "", ""),
	)
	if readErr != nil {
		h.logEvent(ctx, slog.LevelInfo, acct, "publish_invalid_archive")
		httpx.FromError(w, r, &httpx.FieldError{Field: "/bundle", Message: "invalid .hugoplugin archive: " + readErr.Error()})
		return
	}

	valOpts := append([]bundle.ValidateOption{
		bundle.WithValidateLogger(h.logger),
		bundle.WithValidateLogContext(acct, "", ""),
	}, h.validateOpts...)
	if _, valErr := bundle.Validate(ctx, b, valOpts...); valErr != nil {
		detail := valErr.Error()
		var vErr *bundle.ValidationError
		if errors.As(valErr, &vErr) && vErr != nil && len(vErr.Issues) > 0 {
			iss := vErr.Issues[0]
			detail = fmt.Sprintf("plugin bundle validation failed (%s: %s)", iss.Path, iss.Message)
		}
		h.logEvent(ctx, slog.LevelInfo, acct, "publish_invalid_bundle")
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, httpx.Problem{
			Status:  http.StatusUnprocessableEntity,
			Code:    httpx.CodeValidationFailed,
			Detail:  detail,
			Pointer: "/bundle",
		})
		return
	}

	// Verify signature against active (non-revoked) publisher keys BEFORE any blob or DB write (AC-2).
	if envDigest != "" && envDigest != b.CanonicalDigest() {
		h.logEvent(ctx, slog.LevelInfo, acct, "publish_bad_signature")
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeBadSignature, httpx.Problem{
			Status:  http.StatusUnprocessableEntity,
			Code:    httpx.CodeBadSignature,
			Detail:  "signature envelope digest does not match canonical bundle digest",
			Pointer: "/signature",
		})
		return
	}

	activeKeys, kErr := h.publisherKeys.ListActiveByPublisher(ctx, pub.ID)
	if kErr != nil {
		h.logEvent(ctx, slog.LevelError, acct, "publish_keys_lookup_failed")
		httpx.FromError(w, r, kErr)
		return
	}
	matchedKey, verifyErr := install.VerifyWithPublisherKeys(b, sigBytes, activeKeys)
	if verifyErr != nil {
		h.logEvent(ctx, slog.LevelInfo, acct, "publish_bad_signature")
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeBadSignature, httpx.Problem{
			Status:  http.StatusUnprocessableEntity,
			Code:    httpx.CodeBadSignature,
			Detail:  "bundle signature did not verify against any active publisher signing key",
			Pointer: "/signature",
		})
		return
	}

	pluginName := pub.Namespace + "/" + b.Manifest.Name
	var existingPlugin mcpskills.RegistryPlugin
	hasExistingPlugin := false
	if ep, epErr := h.plugins.Get(ctx, pluginName); epErr == nil {
		if ep.PublisherID != pub.ID {
			h.logEvent(ctx, slog.LevelInfo, acct, "publish_plugin_owner_conflict")
			httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, errors.New("plugin name is owned by another publisher"))
			return
		}
		existingPlugin = ep
		hasExistingPlugin = true
	} else if !errors.Is(epErr, ports.ErrNotFound) {
		httpx.FromError(w, r, epErr)
		return
	}

	// Always enforce existing listing protections regardless of whether the
	// caller supplied an explicit `listing`:
	// - Curated (`first_party`/`featured`) plugins require platform registry
	//   admin for ANY new version or listing change (preventing tenant hijack
	//   or downgrade).
	// - Private plugins stay private when `listing` is omitted, and promoting
	//   a private plugin to a public listing requires tenant `registry:admin`
	//   (not merely `registry:write`).
	if hasExistingPlugin && existingPlugin.Listing != "" {
		switch existingPlugin.Listing {
		case string(gen.RegistryListingFirstParty), string(gen.RegistryListingFeatured):
			allowed, pErr := h.isPlatformAdmin(ctx, principal)
			if pErr != nil {
				httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
				return
			}
			if !allowed {
				h.logEvent(ctx, slog.LevelInfo, acct, "publish_listing_forbidden")
				httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("platform registry admin authorization is required to publish to or modify a curated listing"))
				return
			}
			if !listingSpecified {
				listing = existingPlugin.Listing
			}
		case string(gen.RegistryListingPrivate):
			if !listingSpecified {
				listing = string(gen.RegistryListingPrivate)
			} else if listing != string(gen.RegistryListingPrivate) {
				allowed, aErr := h.isRegistryAdmin(ctx, principal, acct)
				if aErr != nil {
					httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
					return
				}
				if !allowed {
					h.logEvent(ctx, slog.LevelInfo, acct, "publish_listing_forbidden")
					httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("registry admin authorization is required to publish a private plugin publicly"))
					return
				}
			}
		default:
			if !listingSpecified {
				listing = existingPlugin.Listing
			}
		}
	}

	if _, evErr := h.versions.GetVersion(ctx, pluginName, b.Manifest.Version); evErr == nil {
		h.logEvent(ctx, slog.LevelInfo, acct, "publish_version_conflict")
		httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, errors.New("plugin version is already published"))
		return
	} else if !errors.Is(evErr, ports.ErrNotFound) {
		httpx.FromError(w, r, evErr)
		return
	}

	// Reject cross-plugin/cross-publisher canonical digest collisions (and
	// re-publication of an already-revoked digest) BEFORE writing blobs or DB
	// rows so no tenant can publish another publisher's bundle digest and later
	// globally revoke it.
	canonicalDigest := b.CanonicalDigest()
	otherPluginDigest, sameRevokedDigest, dErr := h.checkDigestConflict(ctx, pluginName, canonicalDigest)
	if dErr != nil {
		h.logEvent(ctx, slog.LevelError, acct, "publish_digest_check_failed")
		httpx.FromError(w, r, dErr)
		return
	}
	if otherPluginDigest {
		h.logEvent(ctx, slog.LevelInfo, acct, "publish_digest_conflict")
		httpx.ErrorContext(w, ctx, http.StatusConflict, CodeDigestConflict, errors.New("bundle digest is already published under another plugin"))
		return
	}
	if sameRevokedDigest {
		h.logEvent(ctx, slog.LevelInfo, acct, "publish_revoked_digest_conflict")
		httpx.ErrorContext(w, ctx, http.StatusConflict, CodeDigestConflict, errors.New("bundle digest has been revoked and cannot be re-published"))
		return
	}

	// Store verified bundle archive in content-addressed blob storage by digest.
	if fromInline {
		info, putErr := h.blobs.Put(pubBlobCtx, bytes.NewReader(archiveBytes), PluginArchiveContentType)
		if putErr != nil {
			h.logEvent(ctx, slog.LevelError, acct, "publish_blob_put_failed")
			httpx.FromError(w, r, putErr)
			return
		}
		if info.SHA256 != archiveSHA {
			h.logEvent(ctx, slog.LevelError, acct, "publish_blob_digest_mismatch")
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("stored bundle blob digest mismatch"))
			return
		}
	}

	descVal := strings.TrimSpace(b.Manifest.Description)
	if customDesc != nil {
		descVal = *customDesc
	}
	var descPtr *string
	if descVal != "" {
		descPtr = &descVal
	} else if hasExistingPlugin && customDesc == nil && existingPlugin.Description != nil {
		d := *existingPlugin.Description
		descPtr = &d
	}

	keywords := b.Manifest.Keywords
	if hasCustomKeywords {
		keywords = customKeywords
	}
	kwJSON, err := marshalKeywords(keywords)
	if err != nil {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/keywords", Message: err.Error()})
		return
	}
	if len(kwJSON) == 0 && !hasCustomKeywords && hasExistingPlugin && len(existingPlugin.Keywords) > 0 {
		kwJSON = append(mcpskills.NullableJSONRaw(nil), existingPlugin.Keywords...)
	}

	permsJSON, err := marshalPermissions(b)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	now := h.clock.Now().UTC()
	pluginRow := mcpskills.RegistryPlugin{
		Name:        pluginName,
		PublisherID: pub.ID,
		Description: descPtr,
		Keywords:    kwJSON,
		Listing:     listing,
	}
	versionRow := mcpskills.RegistryVersion{
		Name:        pluginName,
		Version:     b.Manifest.Version,
		Digest:      canonicalDigest,
		Signature:   append([]byte(nil), sigBytes...),
		BlobSHA:     archiveSHA,
		Permissions: permsJSON,
		PriceMicros: priceMicros,
		PublishedAt: now,
	}

	persist := func(txCtx context.Context) error {
		// Re-check ownership, listing protections, version immutability, and
		// cross-plugin digest uniqueness atomically inside the transaction so
		// concurrent publishes cannot overwrite an existing version, bypass
		// curated/private listing gates, or introduce a digest collision.
		if ep, epErr := h.plugins.Get(txCtx, pluginName); epErr == nil {
			if ep.PublisherID != pub.ID {
				return ports.ErrConflict
			}
			switch ep.Listing {
			case string(gen.RegistryListingFirstParty), string(gen.RegistryListingFeatured):
				allowed, pErr := h.isPlatformAdmin(txCtx, principal)
				if pErr != nil {
					return pErr
				}
				if !allowed {
					return errListingForbidden
				}
				if !listingSpecified {
					pluginRow.Listing = ep.Listing
				}
			case string(gen.RegistryListingPrivate):
				if !listingSpecified {
					pluginRow.Listing = string(gen.RegistryListingPrivate)
				} else if pluginRow.Listing != string(gen.RegistryListingPrivate) {
					allowed, aErr := h.isRegistryAdmin(txCtx, principal, acct)
					if aErr != nil {
						return aErr
					}
					if !allowed {
						return errListingForbidden
					}
				}
			}
		} else if !errors.Is(epErr, ports.ErrNotFound) {
			return epErr
		}
		if _, evErr := h.versions.GetVersion(txCtx, pluginName, versionRow.Version); evErr == nil {
			return ports.ErrConflict
		} else if !errors.Is(evErr, ports.ErrNotFound) {
			return evErr
		}
		otherDig, revDig, digErr := h.checkDigestConflict(txCtx, pluginName, versionRow.Digest)
		if digErr != nil {
			return digErr
		}
		if otherDig || revDig {
			return errDigestConflict
		}
		if err := h.plugins.Put(txCtx, pluginRow); err != nil {
			return err
		}
		return h.versions.Put(txCtx, versionRow)
	}
	h.publishMu.Lock()
	if h.tx != nil {
		err = h.tx.InTx(ctx, persist)
	} else {
		err = persist(ctx)
	}
	h.publishMu.Unlock()
	if err != nil {
		if errors.Is(err, errDigestConflict) {
			h.logEvent(ctx, slog.LevelInfo, acct, "publish_digest_conflict")
			httpx.ErrorContext(w, ctx, http.StatusConflict, CodeDigestConflict, errors.New("bundle digest conflicts with an existing or revoked registry release"))
			return
		}
		if errors.Is(err, errListingForbidden) {
			h.logEvent(ctx, slog.LevelInfo, acct, "publish_listing_forbidden")
			httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("insufficient authorization to modify this plugin's listing"))
			return
		}
		if errors.Is(err, ports.ErrConflict) {
			h.logEvent(ctx, slog.LevelInfo, acct, "publish_version_conflict")
			httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, errors.New("plugin version is already published"))
			return
		}
		h.logEvent(ctx, slog.LevelError, acct, "publish_persist_failed")
		httpx.FromError(w, r, err)
		return
	}

	latestVersion := versionRow.Version
	if allVers, lvErr := h.listAllVersions(ctx, pluginName); lvErr == nil {
		for i := range allVers {
			if allVers[i].RevokedAt == nil {
				latestVersion = allVers[i].Version
				break
			}
		}
	}

	resp := h.buildVersionResponse(ctx, pluginRow, pub, versionRow, matchedKey.ID, "")
	resp.LatestVersion = &latestVersion
	h.logEvent(ctx, slog.LevelInfo, acct, "published")
	w.Header().Set("Cache-Control", "no-store")
	buildinfo.WriteHealthHeader(w)
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

// RevokeRegistryVersion handles `POST /api/v1/registry/plugins/{name}/versions/{version}/revoke`
// (`operationId: revokeRegistryVersion`, `x-authz: {obj: registry, act: admin}`).
//
// Marks the published version digest revoked, emits `plugin.revoked` on Bus if
// configured, and refuses cross-tenant targets with 404 (unless platform admin
// via Casbin). Safe to retry with `Idempotency-Key`.
func (h *Handler) RevokeRegistryVersion(w http.ResponseWriter, r *http.Request, name string, version string, params gen.RevokeRegistryVersionParams) {
	ctx, acct, principal, ok := resolveCallerContext(r)
	if !ok {
		httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, authzenforcer.ErrUnauthenticated)
		return
	}
	h.withIdempotency(w, r, ctx, acct, params.IdempotencyKey, func(w http.ResponseWriter, r *http.Request) {
		h.serveRevokeRegistryVersion(w, r, r.Context(), acct, principal, name, version)
	})
}

func (h *Handler) serveRevokeRegistryVersion(
	w http.ResponseWriter,
	r *http.Request,
	ctx context.Context,
	acct string,
	principal authzenforcer.Principal,
	name string,
	version string,
) {
	var body gen.RevokeRegistryVersionJSONRequestBody
	if err := decodeStrictJSON(http.MaxBytesReader(w, r.Body, maxMetadataBodyBytes), &body); err != nil {
		if httpx.IsBodyTooLarge(err) {
			httpx.FromError(w, r, err)
			return
		}
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("invalid JSON request body"))
		return
	}

	reason := ""
	if body != nil {
		rawReason, _, rErr := optStringField(body, "reason")
		if rErr != nil {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/reason", Message: "reason must be a string"})
			return
		}
		reason = strings.TrimSpace(rawReason)
		if utf8.RuneCountInString(reason) > maxRevokeReasonRunes {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/reason", Message: "reason must be 500 characters or fewer"})
			return
		}
	}

	isPlatform, pErr := h.isPlatformAdmin(ctx, principal)
	if pErr != nil {
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
		return
	}

	plg, pub, err := h.resolvePluginByName(ctx, name, acct, isPlatform)
	if err != nil {
		if errors.Is(err, errCrossTenantPlugin) {
			h.logEvent(ctx, slog.LevelInfo, acct, "cross_tenant_revoke_not_found")
			authzenforcer.RejectCrossTenant(w, r, principal, "registry", "admin", h.auditor, h.enforcer, h.logger)
			return
		}
		if errors.Is(err, ports.ErrNotFound) {
			httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("registry plugin not found"))
			return
		}
		h.logEvent(ctx, slog.LevelError, acct, "revoke_plugin_lookup_failed")
		httpx.FromError(w, r, err)
		return
	}

	if pub.AccountID != acct && !isPlatform {
		h.logEvent(ctx, slog.LevelInfo, acct, "cross_tenant_revoke_not_found")
		authzenforcer.RejectCrossTenant(w, r, principal, "registry", "admin", h.auditor, h.enforcer, h.logger)
		return
	}

	version = strings.TrimSpace(version)
	var (
		rv             mcpskills.RegistryVersion
		justRevoked    bool
		sharedConflict bool
	)
	h.publishMu.Lock()
	rv, err = h.versions.GetVersion(ctx, plg.Name, version)
	if err == nil && rv.RevokedAt == nil {
		// Defense-in-depth guard: refuse non-platform revocation if pre-existing
		// data shares this canonical digest with another publisher's plugin so a
		// tenant can never globally revoke another publisher's release.
		if !isPlatform {
			var sErr error
			sharedConflict, sErr = h.digestSharedWithOtherPublisher(ctx, plg.Name, pub.AccountID, rv.Digest)
			if sErr != nil {
				err = sErr
			}
		}
		if err == nil && !sharedConflict {
			now := h.clock.Now().UTC()
			if revErr := h.versions.RevokeVersion(ctx, plg.Name, rv.Version, now); revErr != nil {
				err = revErr
			} else {
				rv.RevokedAt = &now
				justRevoked = true
			}
		}
	}
	h.publishMu.Unlock()

	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("registry version not found"))
			return
		}
		h.logEvent(ctx, slog.LevelError, acct, "revoke_persist_failed")
		httpx.FromError(w, r, err)
		return
	}
	if sharedConflict {
		h.logEvent(ctx, slog.LevelInfo, acct, "revoke_digest_conflict")
		httpx.ErrorContext(w, ctx, http.StatusConflict, CodeDigestConflict, errors.New("bundle digest is shared with another publisher's plugin"))
		return
	}
	if justRevoked {
		h.publishRevokedEvent(ctx, acct, plg.Name, rv.Version, rv.Digest, reason)
	}

	resp := h.buildVersionResponse(ctx, plg, pub, rv, "", reason)
	h.logEvent(ctx, slog.LevelInfo, acct, "version_revoked")
	w.Header().Set("Cache-Control", "no-store")
	buildinfo.WriteHealthHeader(w)
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

// OpenVersionBundle opens the content-addressed `.hugoplugin` tar.zst archive
// for (name, version) after checking listing visibility for the caller's
// account and refusing revoked versions with install.ErrRevokedDigest.
//
// This allows a second tenant account to retrieve and install a public plugin
// published by another account while preserving strict isolation for private
// listings and revoked digests.
func (h *Handler) OpenVersionBundle(ctx context.Context, name, version string) (io.ReadCloser, mcpskills.RegistryVersion, mcpskills.Publisher, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, mcpskills.RegistryVersion{}, mcpskills.Publisher{}, err
	}
	principal, _ := authzenforcer.PrincipalFromContext(ctx)
	isPlatform, pErr := h.isPlatformAdmin(ctx, principal)
	if pErr != nil {
		return nil, mcpskills.RegistryVersion{}, mcpskills.Publisher{}, pErr
	}

	plg, pub, err := h.resolvePluginForRead(ctx, name, acct, isPlatform)
	if err != nil {
		if errors.Is(err, errCrossTenantPlugin) {
			return nil, mcpskills.RegistryVersion{}, mcpskills.Publisher{}, ports.ErrNotFound
		}
		return nil, mcpskills.RegistryVersion{}, mcpskills.Publisher{}, err
	}

	rv, err := h.versions.GetVersion(ctx, plg.Name, strings.TrimSpace(version))
	if err != nil {
		return nil, mcpskills.RegistryVersion{}, mcpskills.Publisher{}, err
	}
	if rv.RevokedAt != nil {
		return nil, mcpskills.RegistryVersion{}, mcpskills.Publisher{}, install.ErrRevokedDigest
	}

	pubBlobCtx := ports.WithAccount(ctx, pub.AccountID)
	rc, _, err := h.blobs.Get(pubBlobCtx, rv.BlobSHA)
	if err != nil {
		return nil, mcpskills.RegistryVersion{}, mcpskills.Publisher{}, err
	}
	return rc, rv, pub, nil
}

// --- Plugin resolution, filtering, and response projection helpers ---

var errCrossTenantPlugin = errors.New("registry: cross-tenant plugin access")

func (h *Handler) resolvePluginForRead(
	ctx context.Context,
	rawName string,
	callerAcct string,
	isPlatform bool,
) (mcpskills.RegistryPlugin, mcpskills.Publisher, error) {
	plg, pub, err := h.resolvePluginByName(ctx, rawName, callerAcct, isPlatform)
	if err != nil {
		return mcpskills.RegistryPlugin{}, mcpskills.Publisher{}, err
	}
	if !canViewPlugin(plg, pub, callerAcct, isPlatform) {
		return mcpskills.RegistryPlugin{}, mcpskills.Publisher{}, errCrossTenantPlugin
	}
	return plg, pub, nil
}

func (h *Handler) resolvePluginByName(ctx context.Context, rawName, callerAcct string, isPlatform bool) (mcpskills.RegistryPlugin, mcpskills.Publisher, error) {
	name := strings.ToLower(strings.TrimSpace(rawName))
	if name == "" {
		return mcpskills.RegistryPlugin{}, mcpskills.Publisher{}, ports.ErrNotFound
	}
	if plg, err := h.plugins.Get(ctx, name); err == nil {
		pub, pErr := h.publishers.Get(ctx, plg.PublisherID)
		if pErr != nil {
			return mcpskills.RegistryPlugin{}, mcpskills.Publisher{}, pErr
		}
		return plg, pub, nil
	} else if !errors.Is(err, ports.ErrNotFound) {
		return mcpskills.RegistryPlugin{}, mcpskills.Publisher{}, err
	}

	// If caller passed a bare slug without `<namespace>/`, resolve `<callerNamespace>/<slug>`
	// first, then fall back to an unambiguous visible `/<slug>` suffix match so
	// another tenant's private plugin never makes a public plugin ambiguous.
	if !strings.Contains(name, "/") {
		if callerAcct != "" {
			if myPub, err := h.publishers.GetByAccount(ctx, callerAcct); err == nil {
				candidate := myPub.Namespace + "/" + name
				if plg, gErr := h.plugins.Get(ctx, candidate); gErr == nil {
					return plg, myPub, nil
				}
			}
		}

		type resolvedMatch struct {
			plg mcpskills.RegistryPlugin
			pub mcpskills.Publisher
		}
		suffix := "/" + name
		cursor := ""
		seen := make(map[string]struct{})
		var visible []resolvedMatch
		hasHiddenPrivate := false
		for {
			page, err := h.plugins.List(ctx, ports.ListOpts{
				Cursor: cursor,
				Limit:  ports.MaxPageLimit,
				Filter: map[string]string{"q": name},
			})
			if err != nil {
				return mcpskills.RegistryPlugin{}, mcpskills.Publisher{}, err
			}
			for _, item := range page.Items {
				if !strings.HasSuffix(item.Name, suffix) {
					continue
				}
				pub, pErr := h.publishers.Get(ctx, item.PublisherID)
				if pErr != nil {
					if errors.Is(pErr, ports.ErrNotFound) {
						continue
					}
					return mcpskills.RegistryPlugin{}, mcpskills.Publisher{}, pErr
				}
				if canViewPlugin(item, pub, callerAcct, isPlatform) {
					visible = append(visible, resolvedMatch{plg: item, pub: pub})
					if len(visible) > 1 {
						return mcpskills.RegistryPlugin{}, mcpskills.Publisher{}, ports.ErrNotFound
					}
				} else {
					hasHiddenPrivate = true
				}
			}
			if page.NextCursor == "" {
				break
			}
			if _, dup := seen[page.NextCursor]; dup {
				break
			}
			seen[page.NextCursor] = struct{}{}
			cursor = page.NextCursor
		}
		if len(visible) == 1 {
			return visible[0].plg, visible[0].pub, nil
		}
		if len(visible) == 0 && hasHiddenPrivate {
			return mcpskills.RegistryPlugin{}, mcpskills.Publisher{}, errCrossTenantPlugin
		}
	}

	return mcpskills.RegistryPlugin{}, mcpskills.Publisher{}, ports.ErrNotFound
}

func canViewPlugin(plg mcpskills.RegistryPlugin, pub mcpskills.Publisher, callerAcct string, isPlatform bool) bool {
	if plg.Listing != string(gen.RegistryListingPrivate) {
		return true
	}
	return isPlatform || (callerAcct != "" && pub.AccountID == callerAcct)
}

func matchesPluginFilters(plg mcpskills.RegistryPlugin, pub mcpskills.Publisher, query, keyword string) bool {
	kws := decodeKeywords(plg.Keywords)
	if keyword != "" {
		foundKW := false
		for _, k := range kws {
			if strings.EqualFold(strings.TrimSpace(k), keyword) {
				foundKW = true
				break
			}
		}
		if !foundKW {
			return false
		}
	}
	if query == "" {
		return true
	}
	if strings.Contains(strings.ToLower(plg.Name), query) {
		return true
	}
	if strings.Contains(strings.ToLower(pub.Namespace), query) {
		return true
	}
	if plg.Description != nil && strings.Contains(strings.ToLower(*plg.Description), query) {
		return true
	}
	for _, k := range kws {
		if strings.Contains(strings.ToLower(k), query) {
			return true
		}
	}
	return false
}

func (h *Handler) listAllVersions(ctx context.Context, pluginName string) ([]mcpskills.RegistryVersion, error) {
	var all []mcpskills.RegistryVersion
	cursor := ""
	seen := make(map[string]struct{})
	for {
		page, err := h.versions.ListByPlugin(ctx, pluginName, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
		})
		if err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		if page.NextCursor == "" {
			break
		}
		if _, dup := seen[page.NextCursor]; dup {
			break
		}
		seen[page.NextCursor] = struct{}{}
		cursor = page.NextCursor
	}
	sort.Slice(all, func(i, j int) bool {
		if c := compareSemVer(all[i].Version, all[j].Version); c != 0 {
			return c > 0
		}
		return all[i].PublishedAt.After(all[j].PublishedAt)
	})
	return all, nil
}

func (h *Handler) buildPluginResponse(
	ctx context.Context,
	plg mcpskills.RegistryPlugin,
	pub mcpskills.Publisher,
	vers []mcpskills.RegistryVersion,
	includeVersions bool,
) gen.RegistryPlugin {
	name := plg.Name
	pubID := plg.PublisherID
	ns := pub.Namespace
	listing := plg.Listing
	verified := pub.VerifiedDomain != nil && strings.TrimSpace(*pub.VerifiedDomain) != ""

	resp := gen.RegistryPlugin{
		Name:        &name,
		PublisherId: &pubID,
		Namespace:   &ns,
		Verified:    &verified,
		Listing:     &listing,
	}
	if verified {
		vd := strings.TrimSpace(*pub.VerifiedDomain)
		resp.VerifiedDomain = &vd
	}
	if plg.Description != nil {
		d := *plg.Description
		resp.Description = &d
	}
	if kws := decodeKeywords(plg.Keywords); len(kws) > 0 {
		resp.Keywords = kws
	}

	var latest *mcpskills.RegistryVersion
	for i := range vers {
		if vers[i].RevokedAt == nil {
			latest = &vers[i]
			break
		}
	}
	if latest != nil {
		ver := latest.Version
		dig := latest.Digest
		blobSHA := latest.BlobSHA
		price := latest.PriceMicros
		pubAt := latest.PublishedAt.UTC()
		revoked := false
		sig := base64.StdEncoding.EncodeToString(latest.Signature)

		resp.LatestVersion = &ver
		resp.Version = &ver
		resp.Digest = &dig
		resp.Signature = &sig
		resp.BlobSha = &blobSHA
		resp.Permissions = decodeJSONAny(latest.Permissions)
		resp.PriceMicros = &price
		resp.PublishedAt = &pubAt
		resp.Revoked = &revoked
		if includeVersions {
			h.attachVersionDownloadURL(ctx, pub.AccountID, latest.BlobSHA, &resp.DownloadUrl, &resp.DownloadExpiresAt)
		}
	}

	if includeVersions {
		summaries := make([]gen.RegistryVersionSummary, 0, len(vers))
		for _, rv := range vers {
			sig := base64.StdEncoding.EncodeToString(rv.Signature)
			sum := gen.RegistryVersionSummary{
				Version:     rv.Version,
				Digest:      rv.Digest,
				Signature:   &sig,
				BlobSha:     rv.BlobSHA,
				Permissions: decodeJSONAny(rv.Permissions),
				PriceMicros: rv.PriceMicros,
				Revoked:     rv.RevokedAt != nil,
				PublishedAt: rv.PublishedAt.UTC(),
			}
			if rv.RevokedAt != nil {
				t := rv.RevokedAt.UTC()
				sum.RevokedAt = &t
			} else {
				h.attachVersionDownloadURL(ctx, pub.AccountID, rv.BlobSHA, &sum.DownloadUrl, &sum.DownloadExpiresAt)
			}
			summaries = append(summaries, sum)
		}
		resp.Versions = &summaries
	}

	return resp
}

func (h *Handler) buildVersionResponse(
	ctx context.Context,
	plg mcpskills.RegistryPlugin,
	pub mcpskills.Publisher,
	rv mcpskills.RegistryVersion,
	keyID string,
	reason string,
) gen.RegistryPlugin {
	name := plg.Name
	pubID := plg.PublisherID
	ns := pub.Namespace
	listing := plg.Listing
	verified := pub.VerifiedDomain != nil && strings.TrimSpace(*pub.VerifiedDomain) != ""
	ver := rv.Version
	dig := rv.Digest
	sig := base64.StdEncoding.EncodeToString(rv.Signature)
	blobSHA := rv.BlobSHA
	price := rv.PriceMicros
	pubAt := rv.PublishedAt.UTC()
	revoked := rv.RevokedAt != nil

	resp := gen.RegistryPlugin{
		Name:        &name,
		PublisherId: &pubID,
		Namespace:   &ns,
		Verified:    &verified,
		Listing:     &listing,
		Version:     &ver,
		Digest:      &dig,
		Signature:   &sig,
		BlobSha:     &blobSHA,
		Permissions: decodeJSONAny(rv.Permissions),
		PriceMicros: &price,
		PublishedAt: &pubAt,
		Revoked:     &revoked,
	}
	if verified {
		vd := strings.TrimSpace(*pub.VerifiedDomain)
		resp.VerifiedDomain = &vd
	}
	if plg.Description != nil {
		d := *plg.Description
		resp.Description = &d
	}
	if kws := decodeKeywords(plg.Keywords); len(kws) > 0 {
		resp.Keywords = kws
	}
	if rv.RevokedAt != nil {
		t := rv.RevokedAt.UTC()
		resp.RevokedAt = &t
	} else {
		h.attachVersionDownloadURL(ctx, pub.AccountID, rv.BlobSHA, &resp.DownloadUrl, &resp.DownloadExpiresAt)
	}
	if keyID != "" {
		kid := keyID
		resp.KeyId = &kid
	}
	if reason != "" {
		rs := reason
		resp.Reason = &rs
	}
	return resp
}

func (h *Handler) attachVersionDownloadURL(
	ctx context.Context,
	publisherAccountID string,
	blobSHA string,
	urlDst **string,
	expDst **time.Time,
) {
	if !ports.IsValidSHA256(blobSHA) || strings.TrimSpace(publisherAccountID) == "" {
		return
	}
	pubCtx := ports.WithAccount(ctx, publisherAccountID)
	var (
		signed ports.SignedURL
		err    error
	)
	if h.downloadSigner != nil {
		signed, err = h.downloadSigner(pubCtx, publisherAccountID, blobSHA, h.downloadTTL)
	} else if signer, ok := h.blobs.(downloadURLSigner); ok {
		signed, err = signer.SignedDownloadURL(pubCtx, blobSHA, h.downloadTTL)
	} else {
		return
	}
	if err != nil || strings.TrimSpace(signed.URL) == "" {
		return
	}
	u := signed.URL
	*urlDst = &u
	if !signed.ExpiresAt.IsZero() {
		exp := signed.ExpiresAt.UTC()
		*expDst = &exp
	}
}

func (h *Handler) publishRevokedEvent(ctx context.Context, acct, name, version, digest, reason string) {
	if h.bus == nil {
		return
	}
	ev := gen.PluginRevokedEvent{
		Name:    name,
		Version: version,
		Digest:  digest,
		Reason:  reason,
	}
	payload, err := json.Marshal(ev)
	if err != nil {
		return
	}
	if err := h.bus.Publish(ctx, string(gen.EventTypePluginRevoked), payload); err != nil {
		h.logEvent(ctx, slog.LevelWarn, acct, "revoked_event_publish_failed")
	}
}

// --- Auth, idempotency, JSON parsing, SemVer, and telemetry helpers ---

func resolveCallerContext(r *http.Request) (context.Context, string, authzenforcer.Principal, bool) {
	if r == nil {
		return nil, "", authzenforcer.Principal{}, false
	}
	ctx := r.Context()
	principal, hasPrincipal := authzenforcer.PrincipalFromContext(ctx)
	acct, hasAcct := ports.AccountFromContext(ctx)
	if (!hasAcct || strings.TrimSpace(acct) == "") && hasPrincipal && strings.TrimSpace(principal.AccountID) != "" {
		acct = strings.TrimSpace(principal.AccountID)
		ctx = ports.WithAccount(ctx, acct)
		hasAcct = true
	}
	if !hasAcct || strings.TrimSpace(acct) == "" {
		return ctx, "", principal, false
	}
	acct = strings.TrimSpace(acct)
	if !hasPrincipal {
		principal = authzenforcer.Principal{AccountID: acct}
	}
	return ports.WithAccount(ctx, acct), acct, principal, true
}

var (
	errDigestConflict   = errors.New("registry: canonical bundle digest conflict")
	errListingForbidden = errors.New("registry: listing modification forbidden")
)

func (h *Handler) resolvePublishTarget(
	w http.ResponseWriter,
	r *http.Request,
	ctx context.Context,
	acct string,
	principal authzenforcer.Principal,
	body map[string]any,
) (mcpskills.Publisher, bool) {
	rawNS, _, nsErr := optStringField(body, "namespace")
	if nsErr != nil {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/namespace", Message: "namespace must be a string"})
		return mcpskills.Publisher{}, false
	}
	rawPub, _, pubErr := optStringField(body, "publisher")
	if pubErr != nil {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/publisher", Message: "publisher must be a string"})
		return mcpskills.Publisher{}, false
	}
	rawPubID, _, pidErr := optStringField(body, "publisher_id")
	if pidErr != nil {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/publisher_id", Message: "publisher_id must be a string"})
		return mcpskills.Publisher{}, false
	}

	rawNS = strings.TrimSpace(rawNS)
	rawPub = strings.TrimSpace(rawPub)
	rawPubID = strings.TrimSpace(rawPubID)

	if rawNS == "" && rawPub == "" && rawPubID == "" {
		found, gErr := h.publishers.GetByAccount(ctx, acct)
		if gErr != nil {
			if errors.Is(gErr, ports.ErrNotFound) {
				httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, httpx.Problem{
					Status:  http.StatusUnprocessableEntity,
					Code:    httpx.CodeValidationFailed,
					Detail:  "claim a publisher namespace before publishing plugins",
					Pointer: "/namespace",
				})
				return mcpskills.Publisher{}, false
			}
			httpx.FromError(w, r, gErr)
			return mcpskills.Publisher{}, false
		}
		return found, true
	}

	verifyOwner := func(found mcpskills.Publisher) bool {
		if found.AccountID == acct {
			return true
		}
		allowed, pErr := h.isPlatformAdmin(ctx, principal)
		if pErr != nil {
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
			return false
		}
		if !allowed {
			h.logEvent(ctx, slog.LevelInfo, acct, "cross_tenant_publish_not_found")
			authzenforcer.RejectCrossTenant(w, r, principal, "registry", "write", h.auditor, h.enforcer, h.logger)
			return false
		}
		return true
	}

	resolved := make([]mcpskills.Publisher, 0, 3)

	if rawPubID != "" {
		if !isValidULID(rawPubID) {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/publisher_id", Message: "publisher_id must be a 26-character ULID"})
			return mcpskills.Publisher{}, false
		}
		found, gErr := h.publishers.Get(ctx, rawPubID)
		if gErr != nil {
			if errors.Is(gErr, ports.ErrNotFound) {
				httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("publisher not found"))
				return mcpskills.Publisher{}, false
			}
			httpx.FromError(w, r, gErr)
			return mcpskills.Publisher{}, false
		}
		if !verifyOwner(found) {
			return mcpskills.Publisher{}, false
		}
		resolved = append(resolved, found)
	}

	if rawPub != "" {
		var (
			found mcpskills.Publisher
			gErr  error
		)
		if isValidULID(rawPub) {
			found, gErr = h.publishers.Get(ctx, rawPub)
		} else {
			ns, normErr := NormalizeNamespace(rawPub)
			if normErr != nil {
				httpx.FromError(w, r, &httpx.FieldError{Field: "/publisher", Message: "invalid publisher namespace or ID"})
				return mcpskills.Publisher{}, false
			}
			found, gErr = h.publishers.GetByNamespace(ctx, ns)
		}
		if gErr != nil {
			if errors.Is(gErr, ports.ErrNotFound) {
				httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("publisher not found"))
				return mcpskills.Publisher{}, false
			}
			httpx.FromError(w, r, gErr)
			return mcpskills.Publisher{}, false
		}
		if !verifyOwner(found) {
			return mcpskills.Publisher{}, false
		}
		resolved = append(resolved, found)
	}

	if rawNS != "" {
		ns, normErr := NormalizeNamespace(rawNS)
		if normErr != nil {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/namespace", Message: "invalid publisher namespace"})
			return mcpskills.Publisher{}, false
		}
		found, gErr := h.publishers.GetByNamespace(ctx, ns)
		if gErr != nil {
			if errors.Is(gErr, ports.ErrNotFound) {
				httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("publisher namespace not found"))
				return mcpskills.Publisher{}, false
			}
			httpx.FromError(w, r, gErr)
			return mcpskills.Publisher{}, false
		}
		if !verifyOwner(found) {
			return mcpskills.Publisher{}, false
		}
		resolved = append(resolved, found)
	}

	first := resolved[0]
	for _, other := range resolved[1:] {
		if other.ID != first.ID {
			httpx.FromError(w, r, &httpx.FieldError{
				Field:   "/publisher",
				Message: "namespace, publisher, and publisher_id must refer to the same publisher",
			})
			return mcpskills.Publisher{}, false
		}
	}
	return first, true
}

func (h *Handler) checkDigestConflict(ctx context.Context, pluginName, canonicalDigest string) (otherPlugin bool, samePluginRevoked bool, err error) {
	matches, err := h.listVersionsMatchingDigest(ctx, canonicalDigest)
	if err != nil {
		return false, false, err
	}
	for _, rv := range matches {
		if rv.Name != pluginName {
			return true, false, nil
		}
		if rv.RevokedAt != nil {
			samePluginRevoked = true
		}
	}
	return false, samePluginRevoked, nil
}

func (h *Handler) digestSharedWithOtherPublisher(ctx context.Context, pluginName, ownerAccountID, digest string) (bool, error) {
	matches, err := h.listVersionsMatchingDigest(ctx, digest)
	if err != nil {
		return false, err
	}
	for _, rv := range matches {
		if rv.Name == pluginName {
			continue
		}
		otherPlugin, pErr := h.plugins.Get(ctx, rv.Name)
		if pErr != nil {
			if errors.Is(pErr, ports.ErrNotFound) {
				return true, nil
			}
			return false, pErr
		}
		otherPub, pubErr := h.publishers.Get(ctx, otherPlugin.PublisherID)
		if pubErr != nil {
			if errors.Is(pubErr, ports.ErrNotFound) {
				return true, nil
			}
			return false, pubErr
		}
		if otherPub.AccountID != ownerAccountID {
			return true, nil
		}
	}
	return false, nil
}

func (h *Handler) listVersionsMatchingDigest(ctx context.Context, digest string) ([]mcpskills.RegistryVersion, error) {
	norm, err := install.NormalizeDigest(digest)
	if err != nil {
		return nil, nil
	}
	bare := strings.TrimPrefix(norm, "sha256:")
	upperBare := strings.ToUpper(bare)
	queries := []string{norm}
	for _, candidate := range []string{bare, "sha256:" + upperBare, upperBare} {
		if candidate == "" {
			continue
		}
		dup := false
		for _, existing := range queries {
			if existing == candidate {
				dup = true
				break
			}
		}
		if !dup {
			queries = append(queries, candidate)
		}
	}

	seenRow := make(map[string]struct{})
	var matches []mcpskills.RegistryVersion
	for _, qDig := range queries {
		cursor := ""
		seenCursor := make(map[string]struct{})
		for {
			page, err := h.versions.List(ctx, ports.ListOpts{
				Cursor: cursor,
				Limit:  ports.MaxPageLimit,
				Filter: map[string]string{"digest": qDig},
			})
			if err != nil {
				return nil, err
			}
			for _, rv := range page.Items {
				rvNorm, rErr := install.NormalizeDigest(rv.Digest)
				if (rErr == nil && rvNorm == norm) || strings.EqualFold(strings.TrimSpace(rv.Digest), bare) {
					key := rv.Name + "\x00" + rv.Version
					if _, dup := seenRow[key]; !dup {
						seenRow[key] = struct{}{}
						matches = append(matches, rv)
					}
				}
			}
			if page.NextCursor == "" {
				break
			}
			if _, dup := seenCursor[page.NextCursor]; dup {
				break
			}
			seenCursor[page.NextCursor] = struct{}{}
			cursor = page.NextCursor
		}
	}
	return matches, nil
}

func (h *Handler) isPlatformAdmin(ctx context.Context, principal authzenforcer.Principal) (bool, error) {
	if h.enforcer == nil || strings.TrimSpace(principal.Subject) == "" {
		return false, nil
	}
	return h.enforcer.Enforce(ctx, principal.Subject, authzenforcer.PlatformDomain, "registry", "admin")
}

func (h *Handler) isRegistryAdmin(ctx context.Context, principal authzenforcer.Principal, acct string) (bool, error) {
	if h.enforcer == nil || strings.TrimSpace(principal.Subject) == "" {
		return false, nil
	}
	allowed, err := h.enforcer.Enforce(ctx, principal.Subject, authzenforcer.DomainForAccount(acct), "registry", "admin")
	if err != nil || allowed {
		return allowed, err
	}
	return h.isPlatformAdmin(ctx, principal)
}

func (h *Handler) withIdempotency(
	w http.ResponseWriter,
	r *http.Request,
	ctx context.Context,
	acct string,
	headerParam *gen.IdempotencyKey,
	next func(http.ResponseWriter, *http.Request),
) {
	rawKey := r.Header.Get(httpx.HeaderIdempotencyKey)
	if rawKey == "" && headerParam != nil {
		rawKey = string(*headerParam)
	}
	if rawKey != "" && !isValidIdempotencyKey(rawKey) {
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, httpx.Problem{
			Status:  http.StatusBadRequest,
			Code:    httpx.CodeInvalidRequest,
			Detail:  "Idempotency-Key must be 1 to 128 printable ASCII characters",
			Pointer: "/header/Idempotency-Key",
		})
		return
	}

	rWithTenant := r.WithContext(ctx)
	if rawKey != "" && h.idempotency != nil {
		rScoped := rWithTenant.Clone(ctx)
		rScoped.Header.Set(httpx.HeaderIdempotencyKey, scopeIdempotencyKey(ctx, acct, strings.TrimSpace(rawKey)))
		h.idempotency.Middleware(http.HandlerFunc(next)).ServeHTTP(w, rScoped)
		return
	}
	next(w, rWithTenant)
}

func scopeIdempotencyKey(ctx context.Context, acct, rawKey string) string {
	var principalScope string
	if p, ok := authzenforcer.PrincipalFromContext(ctx); ok {
		principalScope = strings.Join([]string{
			strings.TrimSpace(p.AuthMethod),
			strings.TrimSpace(p.Subject),
			strings.TrimSpace(p.UserID),
		}, "|")
	}
	sum := sha256.Sum256([]byte(acct + "\x00" + principalScope + "\x00" + rawKey))
	return "reg:" + hex.EncodeToString(sum[:])
}

func computeRegistryIdempotencyTTL(requested, downloadTTL time.Duration, hasDownloadSigner bool) time.Duration {
	base := requested
	if base <= 0 {
		base = httpx.DefaultIdempotencyTTL
	}
	if !hasDownloadSigner || downloadTTL <= 0 {
		return base
	}
	// Keep replay TTL strictly shorter than pre-signed download_url expiry so a
	// replayed PublishPlugin response never serves an already-expired URL.
	var maxSafe time.Duration
	if downloadTTL > 2*time.Minute {
		maxSafe = downloadTTL - time.Minute
	} else {
		maxSafe = downloadTTL / 2
		if maxSafe <= 0 {
			maxSafe = time.Millisecond
		}
	}
	if base > maxSafe {
		return maxSafe
	}
	return base
}

// nonTransientIdempotencyRepo avoids caching transient 404/422 mutation
// failures (e.g. DNS TXT not yet propagated or blob upload not yet finalized)
// so clients can safely retry with the same Idempotency-Key.
type nonTransientIdempotencyRepo struct {
	inner ports.Repo[httpx.IdempotencyRecord]
}

func (r *nonTransientIdempotencyRepo) Get(ctx context.Context, id string) (httpx.IdempotencyRecord, error) {
	return r.inner.Get(ctx, id)
}

func (r *nonTransientIdempotencyRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[httpx.IdempotencyRecord], error) {
	return r.inner.List(ctx, opts)
}

func (r *nonTransientIdempotencyRepo) Put(ctx context.Context, rec httpx.IdempotencyRecord) error {
	if rec.StatusCode == http.StatusNotFound || rec.StatusCode == http.StatusUnprocessableEntity {
		return nil
	}
	return r.inner.Put(ctx, rec)
}

func (r *nonTransientIdempotencyRepo) Delete(ctx context.Context, id string) error {
	return r.inner.Delete(ctx, id)
}

func isValidIdempotencyKey(raw string) bool {
	key := strings.TrimSpace(raw)
	if key == "" || len(key) > httpx.MaxIdempotencyKeyLength {
		return false
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		if c < 0x21 || c > 0x7e {
			return false
		}
	}
	return true
}

func (h *Handler) logEvent(ctx context.Context, level slog.Level, accountID, outcome string) {
	if h == nil || h.logger == nil {
		return
	}
	h.logger.LogAttrs(ctx, level, LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
}

func decodeStrictJSON(body io.Reader, dst any) error {
	if body == nil {
		return errors.New("empty body")
	}
	dec := json.NewDecoder(body)
	dec.UseNumber()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("unexpected trailing tokens")
	}
	return nil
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
		return false, true, errors.New("expected boolean")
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
		if err != nil {
			return 0, true, err
		}
		return i, true, nil
	case float64:
		if float64(int64(n)) != n {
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

func optStringSliceField(m map[string]any, key string) ([]string, bool, error) {
	v, ok := m[key]
	if !ok || v == nil {
		return nil, false, nil
	}
	raw, ok := v.([]any)
	if !ok {
		return nil, true, errors.New("expected string array")
	}
	out := make([]string, 0, len(raw))
	for _, elem := range raw {
		s, ok := elem.(string)
		if !ok {
			return nil, true, errors.New("expected string element")
		}
		out = append(out, s)
	}
	return out, true, nil
}

func normalizeListing(raw string) (gen.RegistryListing, bool) {
	switch gen.RegistryListing(strings.ToLower(strings.TrimSpace(raw))) {
	case gen.RegistryListingFirstParty:
		return gen.RegistryListingFirstParty, true
	case gen.RegistryListingFeatured:
		return gen.RegistryListingFeatured, true
	case gen.RegistryListingCommunity:
		return gen.RegistryListingCommunity, true
	case gen.RegistryListingPrivate:
		return gen.RegistryListingPrivate, true
	default:
		return "", false
	}
}

// normalizePublishListing accepts canonical OpenAPI RegistryListing values plus
// CLI publish aliases (`public` -> `community`, `unlisted` -> `private`).
func normalizePublishListing(raw string) (gen.RegistryListing, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(gen.RegistryListingFirstParty), "first-party":
		return gen.RegistryListingFirstParty, true
	case string(gen.RegistryListingFeatured):
		return gen.RegistryListingFeatured, true
	case string(gen.RegistryListingCommunity), "public":
		return gen.RegistryListingCommunity, true
	case string(gen.RegistryListingPrivate), "unlisted":
		return gen.RegistryListingPrivate, true
	default:
		return "", false
	}
}

var errArchiveTooLarge = errors.New("archive exceeds maximum allowed size")

func decodeBase64Bounded(raw string, maxBytes int64) ([]byte, error) {
	cleaned := strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, raw)
	if cleaned == "" {
		return nil, errors.New("empty base64 payload")
	}
	if int64(base64.StdEncoding.DecodedLen(len(cleaned))) > maxBytes+3 {
		return nil, errArchiveTooLarge
	}
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	} {
		decoded, err := enc.DecodeString(cleaned)
		if err == nil {
			if int64(len(decoded)) > maxBytes {
				return nil, errArchiveTooLarge
			}
			return decoded, nil
		}
	}
	return nil, errors.New("invalid base64 payload")
}

func parseSignatureAndEnvelopeDigest(raw string) ([]byte, string, error) {
	trimmed := strings.TrimSpace(raw)
	var envDigest string
	if strings.HasPrefix(trimmed, "{") {
		var env install.SignatureEnvelope
		if err := json.Unmarshal([]byte(trimmed), &env); err != nil {
			return nil, "", install.ErrBadSignature
		}
		if strings.TrimSpace(env.Digest) != "" {
			norm, err := install.NormalizeDigest(env.Digest)
			if err != nil {
				return nil, "", install.ErrBadSignature
			}
			envDigest = norm
		}
	}
	sig, err := install.ParseSignature([]byte(trimmed))
	if err != nil {
		return nil, "", err
	}
	return sig, envDigest, nil
}

func marshalKeywords(keywords []string) (mcpskills.NullableJSONRaw, error) {
	if len(keywords) == 0 {
		return nil, nil
	}
	if len(keywords) > maxKeywordsCount {
		return nil, fmt.Errorf("at most %d keywords are allowed", maxKeywordsCount)
	}
	clean := make([]string, 0, len(keywords))
	seen := make(map[string]struct{}, len(keywords))
	for _, kw := range keywords {
		t := strings.ToLower(strings.TrimSpace(kw))
		if t == "" {
			continue
		}
		if utf8.RuneCountInString(t) > maxKeywordRunes {
			return nil, fmt.Errorf("keyword exceeds %d characters", maxKeywordRunes)
		}
		if _, dup := seen[t]; dup {
			continue
		}
		seen[t] = struct{}{}
		clean = append(clean, t)
	}
	if len(clean) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(clean)
	if err != nil {
		return nil, err
	}
	return mcpskills.NullableJSONRaw(raw), nil
}

func decodeKeywords(raw mcpskills.NullableJSONRaw) []string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	var out []string
	if err := json.Unmarshal(trimmed, &out); err != nil {
		return nil
	}
	return out
}

func marshalPermissions(b *bundle.Bundle) (mcpskills.JSONRaw, error) {
	if b == nil || b.Hugo == nil {
		return mcpskills.JSONRaw("{}"), nil
	}
	raw, err := json.Marshal(b.Hugo.Permissions)
	if err != nil {
		return nil, err
	}
	return mcpskills.JSONRaw(raw), nil
}

func decodeJSONAny(raw mcpskills.JSONRaw) any {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return map[string]any{}
	}
	var out any
	if err := json.Unmarshal(trimmed, &out); err != nil {
		return map[string]any{}
	}
	return out
}

// compareSemVer compares two SemVer 2.0.0 strings, returning +1 if a > b,
// -1 if a < b, or 0 if equal (ignoring build metadata per SemVer §10).
func compareSemVer(a, b string) int {
	pa, oka := parseSemVer(a)
	pb, okb := parseSemVer(b)
	if !oka || !okb {
		return strings.Compare(a, b)
	}
	if pa.major != pb.major {
		return cmpInt(pa.major, pb.major)
	}
	if pa.minor != pb.minor {
		return cmpInt(pa.minor, pb.minor)
	}
	if pa.patch != pb.patch {
		return cmpInt(pa.patch, pb.patch)
	}
	if len(pa.pre) == 0 && len(pb.pre) == 0 {
		return 0
	}
	if len(pa.pre) == 0 {
		return 1
	}
	if len(pb.pre) == 0 {
		return -1
	}
	n := min(len(pa.pre), len(pb.pre))
	for i := 0; i < n; i++ {
		if pa.pre[i] == pb.pre[i] {
			continue
		}
		na, errA := strconv.Atoi(pa.pre[i])
		nb, errB := strconv.Atoi(pb.pre[i])
		switch {
		case errA == nil && errB == nil:
			return cmpInt(na, nb)
		case errA == nil:
			return -1
		case errB == nil:
			return 1
		default:
			return strings.Compare(pa.pre[i], pb.pre[i])
		}
	}
	return cmpInt(len(pa.pre), len(pb.pre))
}

type semVer struct {
	major, minor, patch int
	pre                 []string
}

func parseSemVer(s string) (semVer, bool) {
	s = strings.TrimSpace(s)
	if plus := strings.IndexByte(s, '+'); plus >= 0 {
		s = s[:plus]
	}
	var pre []string
	if dash := strings.IndexByte(s, '-'); dash >= 0 {
		pre = strings.Split(s[dash+1:], ".")
		s = s[:dash]
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return semVer{}, false
	}
	maj, err1 := strconv.Atoi(parts[0])
	minV, err2 := strconv.Atoi(parts[1])
	pat, err3 := strconv.Atoi(parts[2])
	if err1 != nil || err2 != nil || err3 != nil || maj < 0 || minV < 0 || pat < 0 {
		return semVer{}, false
	}
	return semVer{major: maj, minor: minV, patch: pat, pre: pre}, true
}

func cmpInt(a, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

// --- Bounded in-memory idempotency fallback store ---

type memoryIdempotencyRepo struct {
	mu         sync.RWMutex
	clock      ports.Clock
	maxEntries int
	records    map[string]httpx.IdempotencyRecord
}

func newMemoryIdempotencyRepo(clock ports.Clock, maxEntries int) *memoryIdempotencyRepo {
	if clock == nil {
		clock = ports.RealClock{}
	}
	if maxEntries <= 0 {
		maxEntries = maxIdempotencyEntries
	}
	return &memoryIdempotencyRepo{
		clock:      clock,
		maxEntries: maxEntries,
		records:    make(map[string]httpx.IdempotencyRecord),
	}
}

func (m *memoryIdempotencyRepo) Get(ctx context.Context, id string) (httpx.IdempotencyRecord, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return httpx.IdempotencyRecord{}, err
	}
	m.mu.RLock()
	rec, ok := m.records[acct+"\x00"+id]
	m.mu.RUnlock()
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
	prefix := acct + "\x00"
	m.mu.RLock()
	out := make([]httpx.IdempotencyRecord, 0)
	for k, rec := range m.records {
		if strings.HasPrefix(k, prefix) {
			out = append(out, httpx.CloneIdempotencyRecord(rec))
		}
	}
	m.mu.RUnlock()
	return ports.Page[httpx.IdempotencyRecord]{Items: out}, nil
}

func (m *memoryIdempotencyRepo) Put(ctx context.Context, rec httpx.IdempotencyRecord) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	now := m.clock.Now().UTC()
	rec.AccountID = acct
	key := acct + "\x00" + rec.ID

	m.mu.Lock()
	defer m.mu.Unlock()
	for k, v := range m.records {
		if !v.ExpiresAt.IsZero() && !now.Before(v.ExpiresAt) {
			delete(m.records, k)
		}
	}
	if _, exists := m.records[key]; !exists && len(m.records) >= m.maxEntries {
		var oldestKey string
		var oldestAt time.Time
		for k, v := range m.records {
			if oldestKey == "" || v.CreatedAt.Before(oldestAt) {
				oldestKey = k
				oldestAt = v.CreatedAt
			}
		}
		if oldestKey != "" {
			delete(m.records, oldestKey)
		}
	}
	m.records[key] = httpx.CloneIdempotencyRecord(rec)
	return nil
}

func (m *memoryIdempotencyRepo) Delete(ctx context.Context, id string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	m.mu.Lock()
	delete(m.records, acct+"\x00"+id)
	m.mu.Unlock()
	return nil
}

// --- Server composition & hugo-cloud WireApp ---

// registryServer wraps a base gen.ServerInterface to serve all 8 plugin
// registry operations while delegating every other OpenAPI operation to base.
type registryServer struct {
	gen.ServerInterface
	handler *Handler

	base gen.ServerInterface
	app  *app.App
	once sync.Once
}

// WrapServer composes h onto base so all 8 registry operations are served by h
// while every other operation delegates to base (defaulting to gen.Unimplemented{}).
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newRegistryServer(base, h, nil)
	s.resolve()
	return s
}

func newRegistryServer(base gen.ServerInterface, h *Handler, a *app.App) *registryServer {
	if prev, ok := base.(*registryServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	return &registryServer{handler: h, base: base, app: a}
}

func (s *registryServer) resolve() {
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

func (s *registryServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *registryServer) SearchRegistry(w http.ResponseWriter, r *http.Request, params gen.SearchRegistryParams) {
	s.handler.SearchRegistry(w, r, params)
}

func (s *registryServer) GetRegistryPlugin(w http.ResponseWriter, r *http.Request, name string) {
	s.handler.GetRegistryPlugin(w, r, name)
}

func (s *registryServer) ListRegistryVersions(w http.ResponseWriter, r *http.Request, name string, params gen.ListRegistryVersionsParams) {
	s.handler.ListRegistryVersions(w, r, name, params)
}

func (s *registryServer) PublishPlugin(w http.ResponseWriter, r *http.Request, params gen.PublishPluginParams) {
	s.handler.PublishPlugin(w, r, params)
}

func (s *registryServer) GetMyPublisher(w http.ResponseWriter, r *http.Request) {
	s.handler.GetMyPublisher(w, r)
}

func (s *registryServer) ClaimPublisher(w http.ResponseWriter, r *http.Request, params gen.ClaimPublisherParams) {
	s.handler.ClaimPublisher(w, r, params)
}

func (s *registryServer) AddPublisherKey(w http.ResponseWriter, r *http.Request, publisherId string, params gen.AddPublisherKeyParams) {
	s.handler.AddPublisherKey(w, r, publisherId, params)
}

func (s *registryServer) RevokeRegistryVersion(w http.ResponseWriter, r *http.Request, name string, version string, params gen.RevokeRegistryVersionParams) {
	s.handler.RevokeRegistryVersion(w, r, name, version, params)
}

// WireApp wires the plugin registry HTTP handlers into hugo-cloud's API App
// from `cmd/hugo-cloud/wire.go`.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}

	var core *corestore.Store
	if rawCore, ok := a.Repos.Lookup("core.store"); ok {
		if cs, ok := rawCore.(*corestore.Store); ok && cs != nil && cs.DB() != nil {
			core = cs
		}
	}

	pubs, keys, plgs, vers, tx, err := resolveRegistryStores(a, core)
	if err != nil {
		logWireFailure(a.Logger, "wire_registry_store_failed")
		markRegistryNotReady(a, err)
		return
	}
	if pubs == nil || keys == nil || plgs == nil || vers == nil || a.Blobs == nil {
		return
	}

	var enf *authzenforcer.Enforcer
	if rawEnf, ok := a.Repos.Lookup("authz.enforcer"); ok {
		if e, ok := rawEnf.(*authzenforcer.Enforcer); ok {
			enf = e
		}
	}

	var auditor authzenforcer.AuditRecorder
	if core != nil && core.DB() != nil {
		if appStore, appErr := approvals.OpenGORM(core.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); appErr == nil {
			auditor = authzenforcer.NewAuditChainAdapter(appStore.AuditChain())
		}
	}

	var dns TXTResolver
	if rawDNS, ok := a.Repos.Lookup(RepoNameDNS); ok {
		if r, ok := rawDNS.(TXTResolver); ok {
			dns = r
		}
	}

	h, err := NewHandler(Config{
		Publishers:      pubs,
		PublisherKeys:   keys,
		Plugins:         plgs,
		Versions:        vers,
		Blobs:           a.Blobs,
		Tx:              tx,
		Bus:             a.Bus,
		DNS:             dns,
		Enforcer:        enf,
		Auditor:         auditor,
		IdempotencyRepo: a.Repos.Idempotency,
		Clock:           a.Clock,
		Logger:          a.Logger,
	})
	if err != nil {
		logWireFailure(a.Logger, "wire_handler_failed")
		markRegistryNotReady(a, err)
		return
	}

	// Allow up to maxPublishBodyBytes (32 MiB) on POST /api/v1/registry/publish
	// so valid 20 MiB `.hugoplugin` tar.zst archives encoded as base64 JSON
	// (~27 MiB) are not truncated by app.App's default 16 MiB BodyLimit, while
	// preserving the prior body limit on every other API route.
	if a.Config.MaxBodyBytes < maxPublishBodyBytes {
		prevLimit := a.Config.MaxBodyBytes
		if prevLimit <= 0 {
			prevLimit = httpx.DefaultMaxBodyBytes
		}
		a.Config.MaxBodyBytes = maxPublishBodyBytes
		otherLimitMW := httpx.BodyLimit(prevLimit)
		scopedBodyLimit := func(next http.Handler) http.Handler {
			limited := otherLimitMW(next)
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost && r.URL.Path == "/api/v1/registry/publish" {
					next.ServeHTTP(w, r)
					return
				}
				limited.ServeHTTP(w, r)
			})
		}
		a.APIMiddlewares = append([]gen.MiddlewareFunc{scopedBodyLimit}, a.APIMiddlewares...)
	}

	srv := newRegistryServer(a.Server, h, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
}

func resolveRegistryStores(
	a *app.App,
	core *corestore.Store,
) (PublisherStore, PublisherKeyStore, RegistryPluginStore, RegistryVersionStore, ports.Tx, error) {
	var (
		pubs PublisherStore
		keys PublisherKeyStore
		plgs RegistryPluginStore
		vers RegistryVersionStore
	)
	if raw, ok := a.Repos.Lookup(mcpskills.RepoNamePublishers); ok {
		pubs, _ = raw.(PublisherStore)
	}
	if raw, ok := a.Repos.Lookup(mcpskills.RepoNamePublisherKeys); ok {
		keys, _ = raw.(PublisherKeyStore)
	}
	if raw, ok := a.Repos.Lookup(mcpskills.RepoNameRegistryPlugins); ok {
		plgs, _ = raw.(RegistryPluginStore)
	}
	if raw, ok := a.Repos.Lookup(mcpskills.RepoNameRegistryVersions); ok {
		vers, _ = raw.(RegistryVersionStore)
	}

	if pubs != nil && keys != nil && plgs != nil && vers != nil {
		tx := a.Tx
		// Pair with matching *mcpskills.Store Tx when repos are concrete GORM repos
		// and a.Tx does not match the mcpskills store.
		if _, isGORM := pubs.(*mcpskills.PublisherRepo); isGORM {
			if _, txIsMCP := tx.(*mcpskills.Store); !txIsMCP && core != nil && core.DB() != nil {
				dialect := mcpskills.DialectPostgres
				if core.Dialect() == corestore.DialectSQLite {
					dialect = mcpskills.DialectSQLite
				}
				ms, err := mcpskills.NewFromGORM(dialect, core.DB(), mcpskills.WithLogger(a.Logger), mcpskills.WithClock(a.Clock))
				if err != nil {
					return nil, nil, nil, nil, nil, err
				}
				return ms.Publishers(), ms.PublisherKeys(), ms.RegistryPlugins(), ms.RegistryVersions(), ms, nil
			}
		}
		return pubs, keys, plgs, vers, tx, nil
	}

	if core == nil || core.DB() == nil {
		return nil, nil, nil, nil, nil, nil
	}

	dialect := mcpskills.DialectPostgres
	if core.Dialect() == corestore.DialectSQLite {
		dialect = mcpskills.DialectSQLite
	}
	ms, err := mcpskills.NewFromGORM(dialect, core.DB(), mcpskills.WithLogger(a.Logger), mcpskills.WithClock(a.Clock))
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	a.Repos.Register(mcpskills.RepoNamePublishers, ms.Publishers())
	a.Repos.Register(mcpskills.RepoNamePublisherKeys, ms.PublisherKeys())
	a.Repos.Register(mcpskills.RepoNameRegistryPlugins, ms.RegistryPlugins())
	a.Repos.Register(mcpskills.RepoNameRegistryVersions, ms.RegistryVersions())
	return ms.Publishers(), ms.PublisherKeys(), ms.RegistryPlugins(), ms.RegistryVersions(), ms, nil
}

func markRegistryNotReady(a *app.App, err error) {
	if a == nil || err == nil {
		return
	}
	a.AddReadinessCheck("registry", func(context.Context) error {
		return err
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

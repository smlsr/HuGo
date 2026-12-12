// Package registry implements HUGO's cloud plugin registry API
// (`PLG-REGISTRY-API`): publisher namespace claiming, DNS TXT domain
// verification, Ed25519 signing key management (add and revoke), signed
// `.hugoplugin` bundle publication with content-addressed blob storage,
// cursor-paginated plugin search and version listing, and digest revocation.
package registry

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/plugins/install"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log event name for PLG-REGISTRY-API.
	LogEvent = "plg.plg_registry_api"

	// CodeDigestConflict is the RFC 9457 Problem code returned on HTTP 409 when
	// publishing a bundle whose canonical digest is already claimed by another
	// plugin or already revoked, or when a non-platform tenant attempts to
	// revoke a digest shared with another publisher's plugin.
	CodeDigestConflict = "digest_conflict"

	// VerificationTXTPrefix is prepended to a publisher domain when verifying
	// ownership via DNS TXT records (`_hugo-publisher.<domain>`).
	VerificationTXTPrefix = "_hugo-publisher."

	// VerificationTokenPrefix prefixes the deterministic DNS TXT verification
	// record value proving ownership of a domain for a publisher namespace.
	VerificationTokenPrefix = "hugo-publisher-verify="

	// PluginArchiveContentType is the content type stored in ports.Blobs for
	// packed `.hugoplugin` (`tar.zst`) plugin archives.
	PluginArchiveContentType = "application/vnd.hugo.plugin+zstd"

	// DefaultDownloadTTL is the default lifetime for pre-signed bundle GET URLs.
	DefaultDownloadTTL = 5 * time.Minute

	ulidLen               = 26
	maxRevokeReasonRunes  = 500
	maxDomainLen          = 253
	maxDescriptionRunes   = 2000
	maxKeywordsCount      = 64
	maxKeywordRunes       = 64
	maxIdempotencyEntries = 4096
	maxMetadataBodyBytes  = 1 << 20  // 1 MiB for publisher/key/revoke JSON requests
	maxPublishBodyBytes   = 32 << 20 // 32 MiB for base64-encoded <= 20 MiB plugin archives
)

var (
	namespaceRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,61}[a-z0-9]$`)
	domainLblRE = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	ulidRE      = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)
)

// PublisherStore is the repository port for global `publishers` records.
// Satisfied by `*mcpskills.PublisherRepo`.
type PublisherStore interface {
	ports.Repo[mcpskills.Publisher]
	GetByNamespace(ctx context.Context, namespace string) (mcpskills.Publisher, error)
	GetByAccount(ctx context.Context, accountID string) (mcpskills.Publisher, error)
}

// PublisherKeyStore is the repository port for global `publisher_keys` records.
// Satisfied by `*mcpskills.PublisherKeyRepo`.
type PublisherKeyStore interface {
	ports.Repo[mcpskills.PublisherKey]
	ListActiveByPublisher(ctx context.Context, publisherID string) ([]mcpskills.PublisherKey, error)
	Revoke(ctx context.Context, id string, revokedAt time.Time) error
}

// RegistryPluginStore is the repository port for global `registry_plugins` records.
// Satisfied by `*mcpskills.RegistryPluginRepo`.
type RegistryPluginStore = ports.RegistryPluginRepo[mcpskills.RegistryPlugin]

// RegistryVersionStore is the repository port for global `registry_versions` records.
// Satisfied by `*mcpskills.RegistryVersionRepo`.
type RegistryVersionStore interface {
	ports.Repo[mcpskills.RegistryVersion]
	GetVersion(ctx context.Context, name, version string) (mcpskills.RegistryVersion, error)
	ListByPlugin(ctx context.Context, name string, opts ports.ListOpts) (ports.Page[mcpskills.RegistryVersion], error)
	RevokeVersion(ctx context.Context, name, version string, revokedAt time.Time) error
}

// TXTResolver looks up DNS TXT records for publisher domain verification.
// Satisfied by `prodcap.DNSResolver`, `*fake.MemoryDNSResolver`, and the
// default standard-library net.Resolver adapter.
type TXTResolver interface {
	LookupTXT(ctx context.Context, name string) ([]string, error)
}

type netTXTResolver struct{}

func (netTXTResolver) LookupTXT(ctx context.Context, name string) ([]string, error) {
	return net.DefaultResolver.LookupTXT(ctx, name)
}

// NormalizeNamespace validates and normalizes a publisher namespace (2–63
// lowercase ASCII letters, digits, or internal hyphens).
func NormalizeNamespace(raw string) (string, error) {
	ns := strings.ToLower(strings.TrimSpace(raw))
	if !namespaceRE.MatchString(ns) {
		return "", fmt.Errorf("%w: namespace must be 2 to 63 lowercase letters, digits, or hyphens", ports.ErrInvalidInput)
	}
	return ns, nil
}

// NormalizeDomain validates and normalizes a DNS domain name used for
// publisher verification (no scheme, path, port, or IP literal; >= 2 labels).
func NormalizeDomain(raw string) (string, error) {
	d := strings.ToLower(strings.TrimSpace(raw))
	d = strings.TrimSuffix(d, ".")
	if d == "" || len(d) > maxDomainLen {
		return "", fmt.Errorf("%w: domain must be a valid DNS name", ports.ErrInvalidInput)
	}
	if strings.ContainsAny(d, ":/?#@ \t\r\n") {
		return "", fmt.Errorf("%w: domain must not contain scheme, port, path, or whitespace", ports.ErrInvalidInput)
	}
	if net.ParseIP(d) != nil {
		return "", fmt.Errorf("%w: domain must be a DNS hostname, not an IP address", ports.ErrInvalidInput)
	}
	labels := strings.Split(d, ".")
	if len(labels) < 2 {
		return "", fmt.Errorf("%w: domain must include at least two DNS labels", ports.ErrInvalidInput)
	}
	for _, lbl := range labels {
		if !domainLblRE.MatchString(lbl) {
			return "", fmt.Errorf("%w: invalid DNS label in domain", ports.ErrInvalidInput)
		}
	}
	return d, nil
}

// VerificationTXTHost returns the DNS TXT hostname queried to verify domain
// ownership (`_hugo-publisher.<domain>`).
func VerificationTXTHost(domain string) string {
	norm, err := NormalizeDomain(domain)
	if err != nil {
		return VerificationTXTPrefix + strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
	}
	return VerificationTXTPrefix + norm
}

// VerificationTXTValue returns the deterministic DNS TXT challenge value
// expected at `_hugo-publisher.<domain>` for the given account, namespace,
// and domain.
func VerificationTXTValue(accountID, namespace, domain string) string {
	normDomain, err := NormalizeDomain(domain)
	if err != nil {
		normDomain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
	}
	normNS := strings.ToLower(strings.TrimSpace(namespace))
	normAcct := strings.TrimSpace(accountID)

	h := sha256.New()
	_, _ = h.Write([]byte("hugo-publisher-verify:v1\x00"))
	_, _ = h.Write([]byte(normAcct))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(normNS))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(normDomain))
	return VerificationTokenPrefix + hex.EncodeToString(h.Sum(nil))[:32]
}

// KeyFingerprint returns the canonical lowercase `sha256:<hex>` fingerprint
// of a 32-byte Ed25519 public key.
func KeyFingerprint(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// GetMyPublisher handles `GET /api/v1/registry/publishers/me`
// (`operationId: getMyPublisher`, `x-authz: {obj: registry, act: read}`).
func (h *Handler) GetMyPublisher(w http.ResponseWriter, r *http.Request) {
	ctx, acct, _, ok := resolveCallerContext(r)
	if !ok {
		httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, authzenforcer.ErrUnauthenticated)
		return
	}

	pub, err := h.publishers.GetByAccount(ctx, acct)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.logEvent(ctx, slog.LevelInfo, acct, "publisher_not_found")
			httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("publisher not found for account"))
			return
		}
		h.logEvent(ctx, slog.LevelError, acct, "publisher_lookup_failed")
		httpx.FromError(w, r, err)
		return
	}

	keys, err := h.listAllPublisherKeys(ctx, pub.ID)
	if err != nil {
		h.logEvent(ctx, slog.LevelError, acct, "publisher_keys_lookup_failed")
		httpx.FromError(w, r, err)
		return
	}

	resp := buildPublisherResponse(pub, keys, nil, "")
	h.logEvent(ctx, slog.LevelInfo, acct, "get_my_publisher_ok")
	buildinfo.WriteHealthHeader(w)
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

// ClaimPublisher handles `POST /api/v1/registry/publishers`
// (`operationId: claimPublisher`, `x-authz: {obj: registry, act: admin}`).
//
// Claims a unique lowercase publisher namespace for the authenticated account
// and optionally performs DNS TXT domain verification against
// `_hugo-publisher.<domain>`. Safe to retry with `Idempotency-Key`.
func (h *Handler) ClaimPublisher(w http.ResponseWriter, r *http.Request, params gen.ClaimPublisherParams) {
	ctx, acct, principal, ok := resolveCallerContext(r)
	if !ok {
		httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, authzenforcer.ErrUnauthenticated)
		return
	}
	h.withIdempotency(w, r, ctx, acct, params.IdempotencyKey, func(w http.ResponseWriter, r *http.Request) {
		h.serveClaimPublisher(w, r, r.Context(), acct, principal)
	})
}

func (h *Handler) serveClaimPublisher(w http.ResponseWriter, r *http.Request, ctx context.Context, acct string, _ authzenforcer.Principal) {
	var body gen.ClaimPublisherJSONRequestBody
	if err := decodeStrictJSON(http.MaxBytesReader(w, r.Body, maxMetadataBodyBytes), &body); err != nil {
		if httpx.IsBodyTooLarge(err) {
			httpx.FromError(w, r, err)
			return
		}
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("invalid JSON request body"))
		return
	}
	if body == nil {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/namespace", Message: "namespace is required"})
		return
	}

	rawNS, hasNS, err := optStringField(body, "namespace")
	if err != nil {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/namespace", Message: "namespace must be a string"})
		return
	}
	var ns string
	if hasNS && strings.TrimSpace(rawNS) != "" {
		ns, err = NormalizeNamespace(rawNS)
		if err != nil {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/namespace", Message: "namespace must be 2 to 63 lowercase letters, digits, or hyphens"})
			return
		}
	}

	rawDomain, hasDomain, err := optStringField(body, "domain")
	if err != nil {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/domain", Message: "domain must be a string"})
		return
	}
	var domain string
	if hasDomain && strings.TrimSpace(rawDomain) != "" {
		domain, err = NormalizeDomain(rawDomain)
		if err != nil {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/domain", Message: "domain must be a valid DNS hostname"})
			return
		}
	}

	verifyDomain, _, err := optBoolField(body, "verify_domain")
	if err != nil {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/verify_domain", Message: "verify_domain must be a boolean"})
		return
	}

	existingByAcct, acctErr := h.publishers.GetByAccount(ctx, acct)
	if acctErr != nil && !errors.Is(acctErr, ports.ErrNotFound) {
		h.logEvent(ctx, slog.LevelError, acct, "claim_lookup_failed")
		httpx.FromError(w, r, acctErr)
		return
	}
	hasExisting := acctErr == nil

	if !hasExisting && ns == "" {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/namespace", Message: "namespace is required"})
		return
	}
	if hasExisting && ns == "" {
		ns = existingByAcct.Namespace
	}
	if hasExisting && existingByAcct.Namespace != ns {
		h.logEvent(ctx, slog.LevelInfo, acct, "claim_account_conflict")
		httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, errors.New("account already owns a different publisher namespace"))
		return
	}

	if !hasExisting {
		if taken, nsErr := h.publishers.GetByNamespace(ctx, ns); nsErr == nil {
			if taken.AccountID != acct {
				h.logEvent(ctx, slog.LevelInfo, acct, "claim_namespace_taken")
				httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, errors.New("publisher namespace is already claimed"))
				return
			}
			existingByAcct = taken
			hasExisting = true
		} else if !errors.Is(nsErr, ports.ErrNotFound) {
			h.logEvent(ctx, slog.LevelError, acct, "claim_namespace_lookup_failed")
			httpx.FromError(w, r, nsErr)
			return
		}
	}

	now := h.clock.Now().UTC()
	var pub mcpskills.Publisher
	if hasExisting {
		pub = existingByAcct
	} else {
		pub = mcpskills.Publisher{
			ID:        mcpskills.NewULID(),
			AccountID: acct,
			Namespace: ns,
			CreatedAt: now,
		}
	}

	pendingDomain := ""
	if domain != "" {
		matched, verifyErr := h.checkDomainTXT(ctx, acct, pub.Namespace, domain)
		if verifyErr != nil {
			h.logEvent(ctx, slog.LevelInfo, acct, "domain_verification_dns_failed")
		}
		if matched {
			domCopy := domain
			pub.VerifiedDomain = &domCopy
		} else if verifyDomain {
			h.logEvent(ctx, slog.LevelInfo, acct, "domain_verification_failed")
			httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, httpx.Problem{
				Status:  http.StatusUnprocessableEntity,
				Code:    httpx.CodeValidationFailed,
				Detail:  fmt.Sprintf("DNS TXT verification failed: publish %s at %s", VerificationTXTValue(acct, pub.Namespace, domain), VerificationTXTHost(domain)),
				Pointer: "/domain",
			})
			return
		} else {
			pendingDomain = domain
		}
	}

	if err := h.publishers.Put(ctx, pub); err != nil {
		if errors.Is(err, ports.ErrConflict) {
			h.logEvent(ctx, slog.LevelInfo, acct, "claim_namespace_conflict")
			httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, errors.New("publisher namespace is already claimed"))
			return
		}
		h.logEvent(ctx, slog.LevelError, acct, "claim_persist_failed")
		httpx.FromError(w, r, err)
		return
	}

	keys, err := h.listAllPublisherKeys(ctx, pub.ID)
	if err != nil {
		h.logEvent(ctx, slog.LevelError, acct, "publisher_keys_lookup_failed")
		httpx.FromError(w, r, err)
		return
	}

	resp := buildPublisherResponse(pub, keys, nil, pendingDomain)
	outcome := "publisher_claimed"
	if pub.VerifiedDomain != nil && *pub.VerifiedDomain != "" {
		outcome = "publisher_domain_verified"
	}
	h.logEvent(ctx, slog.LevelInfo, acct, outcome)
	w.Header().Set("Cache-Control", "no-store")
	buildinfo.WriteHealthHeader(w)
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

// VerifyPublisherDomain checks DNS TXT ownership at `_hugo-publisher.<domain>`
// for publisherID and updates `publishers.verified_domain` on match.
func (h *Handler) VerifyPublisherDomain(ctx context.Context, publisherID, domain string) (mcpskills.Publisher, error) {
	if !isValidULID(publisherID) {
		return mcpskills.Publisher{}, ports.ErrNotFound
	}
	normDomain, err := NormalizeDomain(domain)
	if err != nil {
		return mcpskills.Publisher{}, err
	}
	pub, err := h.publishers.Get(ctx, publisherID)
	if err != nil {
		return mcpskills.Publisher{}, err
	}
	matched, err := h.checkDomainTXT(ctx, pub.AccountID, pub.Namespace, normDomain)
	if err != nil {
		return mcpskills.Publisher{}, fmt.Errorf("%w: DNS TXT lookup failed for %s", ports.ErrInvalidInput, VerificationTXTHost(normDomain))
	}
	if !matched {
		return mcpskills.Publisher{}, fmt.Errorf("%w: expected TXT record not found at %s", ports.ErrInvalidInput, VerificationTXTHost(normDomain))
	}
	pub.VerifiedDomain = &normDomain
	if err := h.publishers.Put(ctx, pub); err != nil {
		return mcpskills.Publisher{}, err
	}
	h.logEvent(ctx, slog.LevelInfo, pub.AccountID, "publisher_domain_verified")
	return pub, nil
}

func (h *Handler) checkDomainTXT(ctx context.Context, accountID, namespace, domain string) (bool, error) {
	host := VerificationTXTHost(domain)
	expected := VerificationTXTValue(accountID, namespace, domain)
	records, err := h.dns.LookupTXT(ctx, host)
	if err != nil {
		return false, err
	}
	for _, rec := range records {
		cleaned := strings.TrimSpace(strings.Trim(rec, `"`))
		if subtle.ConstantTimeCompare([]byte(cleaned), []byte(expected)) == 1 {
			return true, nil
		}
	}
	return false, nil
}

// AddPublisherKey handles `POST /api/v1/registry/publishers/{publisherId}/keys`
// (`operationId: addPublisherKey`, `x-authz: {obj: registry, act: admin}`).
//
// Registers a new Ed25519 public key or revokes an existing key belonging to
// `publisherId`. Cross-tenant `publisherId` references return 404 without
// leaking existence unless platform-authorized via Casbin. Safe to retry with
// `Idempotency-Key`.
func (h *Handler) AddPublisherKey(w http.ResponseWriter, r *http.Request, publisherId string, params gen.AddPublisherKeyParams) {
	ctx, acct, principal, ok := resolveCallerContext(r)
	if !ok {
		httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, authzenforcer.ErrUnauthenticated)
		return
	}
	h.withIdempotency(w, r, ctx, acct, params.IdempotencyKey, func(w http.ResponseWriter, r *http.Request) {
		h.serveAddPublisherKey(w, r, r.Context(), acct, principal, publisherId)
	})
}

func (h *Handler) serveAddPublisherKey(
	w http.ResponseWriter,
	r *http.Request,
	ctx context.Context,
	acct string,
	principal authzenforcer.Principal,
	publisherID string,
) {
	publisherID = strings.TrimSpace(publisherID)
	if !isValidULID(publisherID) {
		httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("publisher not found"))
		return
	}

	pub, err := h.publishers.Get(ctx, publisherID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("publisher not found"))
			return
		}
		h.logEvent(ctx, slog.LevelError, acct, "publisher_lookup_failed")
		httpx.FromError(w, r, err)
		return
	}

	if pub.AccountID != acct {
		allowed, pErr := h.isPlatformAdmin(ctx, principal)
		if pErr != nil {
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
			return
		}
		if !allowed {
			h.logEvent(ctx, slog.LevelInfo, acct, "cross_tenant_publisher_key_not_found")
			authzenforcer.RejectCrossTenant(w, r, principal, "registry", "admin", h.auditor, h.enforcer, h.logger)
			return
		}
	}

	var body gen.AddPublisherKeyJSONRequestBody
	if err := decodeStrictJSON(http.MaxBytesReader(w, r.Body, maxMetadataBodyBytes), &body); err != nil {
		if httpx.IsBodyTooLarge(err) {
			httpx.FromError(w, r, err)
			return
		}
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("invalid JSON request body"))
		return
	}
	if body == nil {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/public_key", Message: "public_key is required"})
		return
	}

	actionRaw, _, err := optStringField(body, "action")
	if err != nil {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/action", Message: "action must be a string"})
		return
	}
	action := strings.ToLower(strings.TrimSpace(actionRaw))

	revokeKeyID, hasRevokeKeyID, err := optStringField(body, "revoke_key_id")
	if err != nil {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/revoke_key_id", Message: "revoke_key_id must be a string"})
		return
	}
	keyIDField, _, err := optStringField(body, "key_id")
	if err != nil {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/key_id", Message: "key_id must be a string"})
		return
	}
	revokeFlag, _, err := optBoolField(body, "revoke")
	if err != nil {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/revoke", Message: "revoke must be a boolean"})
		return
	}

	isRevoke := action == "revoke" || revokeFlag || (hasRevokeKeyID && strings.TrimSpace(revokeKeyID) != "")
	if action != "" && action != "add" && action != "revoke" {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/action", Message: "action must be add or revoke"})
		return
	}

	if isRevoke {
		targetKeyID := strings.TrimSpace(revokeKeyID)
		if targetKeyID == "" {
			targetKeyID = strings.TrimSpace(keyIDField)
		}
		if !isValidULID(targetKeyID) {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/key_id", Message: "key_id must be a 26-character ULID"})
			return
		}
		revokedKey, rErr := h.RevokePublisherKey(ctx, pub.ID, targetKeyID)
		if rErr != nil {
			if errors.Is(rErr, ports.ErrNotFound) {
				httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("publisher key not found"))
				return
			}
			h.logEvent(ctx, slog.LevelError, acct, "publisher_key_revoke_failed")
			httpx.FromError(w, r, rErr)
			return
		}
		keys, err := h.listAllPublisherKeys(ctx, pub.ID)
		if err != nil {
			httpx.FromError(w, r, err)
			return
		}
		resp := buildPublisherResponse(pub, keys, &revokedKey, "")
		w.Header().Set("Cache-Control", "no-store")
		buildinfo.WriteHealthHeader(w)
		_ = httpx.WriteJSON(w, http.StatusOK, resp)
		return
	}

	rawPubKey, hasPubKey, err := optStringField(body, "public_key")
	if err != nil || !hasPubKey || strings.TrimSpace(rawPubKey) == "" {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/public_key", Message: "public_key is required (Ed25519 PEM, base64, or hex)"})
		return
	}

	parsedKey, err := install.ParsePublicKey([]byte(rawPubKey))
	if err != nil {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/public_key", Message: "public_key must be a valid Ed25519 public key (PEM, base64, or 64-char hex)"})
		return
	}

	activeKeys, err := h.publisherKeys.ListActiveByPublisher(ctx, pub.ID)
	if err != nil {
		h.logEvent(ctx, slog.LevelError, acct, "publisher_keys_lookup_failed")
		httpx.FromError(w, r, err)
		return
	}
	for _, existing := range activeKeys {
		if len(existing.PublicKey) == len(parsedKey) && subtle.ConstantTimeCompare(existing.PublicKey, parsedKey) == 1 {
			h.logEvent(ctx, slog.LevelInfo, acct, "publisher_key_duplicate")
			httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, errors.New("public key is already active for this publisher"))
			return
		}
	}

	newKey := mcpskills.PublisherKey{
		ID:          mcpskills.NewULID(),
		PublisherID: pub.ID,
		PublicKey:   append([]byte(nil), parsedKey...),
	}
	if err := h.publisherKeys.Put(ctx, newKey); err != nil {
		h.logEvent(ctx, slog.LevelError, acct, "publisher_key_persist_failed")
		httpx.FromError(w, r, err)
		return
	}

	keys, err := h.listAllPublisherKeys(ctx, pub.ID)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	h.logEvent(ctx, slog.LevelInfo, acct, "publisher_key_added")
	resp := buildPublisherResponse(pub, keys, &newKey, "")
	w.Header().Set("Cache-Control", "no-store")
	buildinfo.WriteHealthHeader(w)
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

// RevokePublisherKey idempotently revokes keyID belonging to publisherID so
// future publishes signed by that key fail with 422 bad_signature.
func (h *Handler) RevokePublisherKey(ctx context.Context, publisherID, keyID string) (mcpskills.PublisherKey, error) {
	if !isValidULID(publisherID) || !isValidULID(keyID) {
		return mcpskills.PublisherKey{}, ports.ErrNotFound
	}
	key, err := h.publisherKeys.Get(ctx, keyID)
	if err != nil {
		return mcpskills.PublisherKey{}, err
	}
	if key.PublisherID != publisherID {
		return mcpskills.PublisherKey{}, ports.ErrNotFound
	}
	if key.RevokedAt != nil {
		return key, nil
	}
	now := h.clock.Now().UTC()
	if err := h.publisherKeys.Revoke(ctx, key.ID, now); err != nil {
		return mcpskills.PublisherKey{}, err
	}
	key.RevokedAt = &now
	acctID := ""
	if pub, pErr := h.publishers.Get(ctx, publisherID); pErr == nil {
		acctID = pub.AccountID
	}
	h.logEvent(ctx, slog.LevelInfo, acctID, "publisher_key_revoked")
	return key, nil
}

func (h *Handler) listAllPublisherKeys(ctx context.Context, publisherID string) ([]mcpskills.PublisherKey, error) {
	var all []mcpskills.PublisherKey
	cursor := ""
	seen := make(map[string]struct{})
	for {
		page, err := h.publisherKeys.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
			Filter: map[string]string{"publisher_id": publisherID},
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
	return all, nil
}

func toPublisherKeyInfo(k mcpskills.PublisherKey) gen.PublisherKeyInfo {
	info := gen.PublisherKeyInfo{
		Id:          k.ID,
		PublisherId: k.PublisherID,
		PublicKey:   base64.StdEncoding.EncodeToString(k.PublicKey),
		Fingerprint: KeyFingerprint(ed25519.PublicKey(k.PublicKey)),
		Revoked:     k.RevokedAt != nil,
	}
	if len(k.PublicKey) == ed25519.PublicKeySize {
		if pemBytes, err := install.EncodePublicKeyPEM(ed25519.PublicKey(k.PublicKey)); err == nil {
			pemStr := string(pemBytes)
			info.PublicKeyPem = &pemStr
		}
	}
	if k.RevokedAt != nil {
		t := k.RevokedAt.UTC()
		info.RevokedAt = &t
	}
	return info
}

func buildPublisherResponse(
	pub mcpskills.Publisher,
	keys []mcpskills.PublisherKey,
	focusKey *mcpskills.PublisherKey,
	pendingDomain string,
) gen.RegistryPlugin {
	pubID := pub.ID
	ns := pub.Namespace
	createdAt := pub.CreatedAt.UTC()
	verified := pub.VerifiedDomain != nil && strings.TrimSpace(*pub.VerifiedDomain) != ""

	keyInfos := make([]gen.PublisherKeyInfo, 0, len(keys))
	for _, k := range keys {
		keyInfos = append(keyInfos, toPublisherKeyInfo(k))
	}

	resp := gen.RegistryPlugin{
		PublisherId: &pubID,
		Namespace:   &ns,
		Verified:    &verified,
		CreatedAt:   &createdAt,
		Keys:        &keyInfos,
	}
	if verified {
		vd := strings.TrimSpace(*pub.VerifiedDomain)
		resp.VerifiedDomain = &vd
	}
	if pendingDomain != "" {
		dom := pendingDomain
		txtHost := VerificationTXTHost(pendingDomain)
		txtVal := VerificationTXTValue(pub.AccountID, pub.Namespace, pendingDomain)
		resp.VerificationDomain = &dom
		resp.VerificationTxtHost = &txtHost
		resp.VerificationTxtValue = &txtVal
	}
	if focusKey != nil {
		ki := toPublisherKeyInfo(*focusKey)
		kid := focusKey.ID
		resp.KeyId = &kid
		resp.Key = &ki
	}
	return resp
}

func isValidULID(s string) bool {
	return len(s) == ulidLen && ulidRE.MatchString(s)
}

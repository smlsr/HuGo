package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/devices"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// gatewayMetaStatusConfigured marks a companion mcp_gateway_connections row
	// holding non-secret server ref metadata (env_refs, header_refs, domain,
	// connector_id) before OAuth is connected.
	gatewayMetaStatusConfigured = "configured"
	// gatewayMetaStatusConnected marks a companion row whose OAuth token bundle
	// is connected.
	gatewayMetaStatusConnected = "connected"

	headerTargetAccount = "X-Hugo-Account"
)

var (
	// errCrossTenantAccess is returned internally when a resource lookup or
	// explicit ID targets another tenant (or missing cross-tenant entity) and
	// must be answered with 404 + cross-tenant refusal audit.
	errCrossTenantAccess = errors.New("api mcp: cross-tenant access")

	// errForbiddenAccess is returned internally on same-tenant authorization
	// denial.
	errForbiddenAccess = errors.New("api mcp: forbidden")

	// errSecretsUnavailable is returned when the tenant secret store is not configured.
	errSecretsUnavailable = errors.New("api mcp: tenant secret store unavailable")
)

// persistedServerMeta is the non-secret JSON metadata persisted in
// mcp_gateway_connections.token_ciphertext (ID == server.ID) so server
// Env/Headers secret references, Domain, ConnectorID, and OAuth status survive
// updates and process restarts without ever storing raw secret values.
type persistedServerMeta struct {
	EnvRefs        map[string]string `json:"env_refs,omitempty"`
	HeaderRefs     map[string]string `json:"header_refs,omitempty"`
	Domain         string            `json:"domain,omitempty"`
	ConnectorID    string            `json:"connector_id,omitempty"`
	OAuthConnected bool              `json:"oauth_connected,omitempty"`
}

// resolveEnforcer returns the configured Casbin enforcer, falling back lazily
// to h.app.Enforcer or h.app.Repos.Lookup("authz.enforcer") when wired through
// cmd/hugo-cloud/wire.go regardless of registration order.
func (h *Handler) resolveEnforcer() (app.Enforcer, *authzenforcer.Enforcer) {
	if h.enforcer != nil {
		concrete, _ := h.enforcer.(*authzenforcer.Enforcer)
		return h.enforcer, concrete
	}
	if h.app != nil {
		if h.app.Enforcer != nil {
			concrete, _ := h.app.Enforcer.(*authzenforcer.Enforcer)
			return h.app.Enforcer, concrete
		}
		if h.app.Repos != nil {
			if raw, ok := h.app.Repos.Lookup("authz.enforcer"); ok {
				if enf, ok := raw.(app.Enforcer); ok && enf != nil {
					concrete, _ := enf.(*authzenforcer.Enforcer)
					return enf, concrete
				}
			}
		}
	}
	return nil, nil
}

// resolveAuthzAuditor returns the authorization refusal auditor when wired.
func (h *Handler) resolveAuthzAuditor() authzenforcer.AuditRecorder {
	if h.authzAuditor != nil {
		return h.authzAuditor
	}
	if h.app != nil && h.app.Repos != nil {
		if raw, ok := h.app.Repos.Lookup("authz.auditor"); ok {
			if aud, ok := raw.(authzenforcer.AuditRecorder); ok && aud != nil {
				return aud
			}
		}
	}
	return nil
}

// authorize enforces fail-closed Casbin authorization for every protected MCP
// and integration operation, binding the verified tenant account onto the
// returned request context.
func (h *Handler) authorize(w http.ResponseWriter, r *http.Request, obj, act, op string) (string, authzenforcer.Principal, *http.Request, bool) {
	if h.localMode {
		return h.authorizeLocal(w, r, obj, act, op)
	}

	enf, _ := h.resolveEnforcer()
	if enf == nil {
		h.logOutcome(r.Context(), "", "", "enforcer_unavailable", op)
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("authorization enforcer unavailable"))
		return "", authzenforcer.Principal{}, r, false
	}

	principal, hasPrincipal := authzenforcer.PrincipalFromContext(r.Context())
	if !hasPrincipal || strings.TrimSpace(principal.Subject) == "" || strings.TrimSpace(principal.AccountID) == "" {
		h.logOutcome(r.Context(), "", "", "unauthenticated", op)
		httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
		return "", authzenforcer.Principal{}, r, false
	}

	// Reject any cross-tenant account mismatch in context or X-Hugo-Account header.
	if ctxAcct, ok := ports.AccountFromContext(r.Context()); ok && strings.TrimSpace(ctxAcct) != "" {
		if !sameAccountIdentifier(principal, ctxAcct) {
			h.rejectCrossTenant(w, r, principal, obj, act, op)
			return "", authzenforcer.Principal{}, r, false
		}
	}
	if hdrAcct := strings.TrimSpace(r.Header.Get(headerTargetAccount)); hdrAcct != "" {
		if !sameAccountIdentifier(principal, hdrAcct) {
			h.rejectCrossTenant(w, r, principal, obj, act, op)
			return "", authzenforcer.Principal{}, r, false
		}
	}

	allowed, err := enf.Enforce(r.Context(), principal.Subject, principal.Domain(), obj, act)
	if err != nil {
		h.logOutcome(r.Context(), principal.AccountID, "", "authz_error", op)
		httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
		return "", authzenforcer.Principal{}, r, false
	}
	if !allowed {
		h.recordAuthzRefusal(r.Context(), principal, obj, act, op, "forbidden", http.StatusForbidden)
		h.logOutcome(r.Context(), principal.AccountID, "", "forbidden", op)
		httpx.ErrorContext(w, r.Context(), http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
		return "", authzenforcer.Principal{}, r, false
	}

	acct := strings.TrimSpace(principal.AccountID)
	r = r.WithContext(ports.WithAccount(r.Context(), acct))
	return acct, principal, r, true
}

// authorizeLocal handles hugod local-mode requests:
//   - Only trusts X-Hugo-Actor / X-Hugo-Scopes / X-Hugo-Account over verified
//     botapp.TransportTunnel streams.
//   - On loopback / Unix socket, ignores spoofed X-Hugo-* headers; allows
//     verified local install owners (localapi.Identity.IsOwner) and enforces
//     Casbin fail-closed for all non-owner callers.
func (h *Handler) authorizeLocal(w http.ResponseWriter, r *http.Request, obj, act, op string) (string, authzenforcer.Principal, *http.Request, bool) {
	transport := botapp.TransportFromContext(r.Context())

	if transport == botapp.TransportTunnel {
		actor := strings.TrimSpace(r.Header.Get(localapi.HeaderActor))
		if actor == "" {
			if id, ok := localapi.IdentityFromContext(r.Context()); ok {
				actor = strings.TrimSpace(id.Actor)
			}
		}
		if actor == "" {
			h.logOutcome(r.Context(), "", "", "unauthenticated", op)
			httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
			return "", authzenforcer.Principal{}, r, false
		}

		ctxAcct, _ := ports.AccountFromContext(r.Context())
		ctxAcct = strings.TrimSpace(ctxAcct)
		var idAcct string
		if id, ok := localapi.IdentityFromContext(r.Context()); ok {
			idAcct = strings.TrimSpace(id.AccountID)
		}
		hdrAcct := strings.TrimSpace(r.Header.Get(localapi.HeaderAccount))
		acct := ctxAcct
		if acct == "" {
			acct = idAcct
		}
		if acct == "" {
			acct = hdrAcct
		}
		if acct == "" {
			h.logOutcome(r.Context(), "", "", "unauthenticated", op)
			httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
			return "", authzenforcer.Principal{}, r, false
		}

		principal := authzenforcer.Principal{
			Subject:   actor,
			AccountID: acct,
		}
		if (ctxAcct != "" && hdrAcct != "" && !strings.EqualFold(ctxAcct, hdrAcct)) ||
			(idAcct != "" && hdrAcct != "" && !strings.EqualFold(idAcct, hdrAcct)) ||
			(ctxAcct != "" && idAcct != "" && !strings.EqualFold(ctxAcct, idAcct)) {
			h.rejectCrossTenant(w, r, principal, obj, act, op)
			return "", authzenforcer.Principal{}, r, false
		}

		scopesRaw := strings.TrimSpace(r.Header.Get(localapi.HeaderScopes))
		var scopes []string
		if scopesRaw != "" {
			scopes = parseLocalScopes(scopesRaw)
		} else if id, ok := localapi.IdentityFromContext(r.Context()); ok {
			scopes = id.Scopes
		}
		if !localScopesPermit(scopes, obj, act) {
			h.recordAuthzRefusal(r.Context(), principal, obj, act, op, "forbidden", http.StatusForbidden)
			h.logOutcome(r.Context(), acct, "", "forbidden", op)
			httpx.ErrorContext(w, r.Context(), http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
			return "", authzenforcer.Principal{}, r, false
		}
		if enf, _ := h.resolveEnforcer(); enf != nil {
			allowed, err := enf.Enforce(r.Context(), principal.Subject, principal.Domain(), obj, act)
			if err != nil {
				h.logOutcome(r.Context(), acct, "", "authz_error", op)
				httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
				return "", authzenforcer.Principal{}, r, false
			}
			if !allowed {
				h.recordAuthzRefusal(r.Context(), principal, obj, act, op, "forbidden", http.StatusForbidden)
				h.logOutcome(r.Context(), acct, "", "forbidden", op)
				httpx.ErrorContext(w, r.Context(), http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
				return "", authzenforcer.Principal{}, r, false
			}
		}

		r = r.WithContext(ports.WithAccount(r.Context(), acct))
		return acct, principal, r, true
	}

	// Non-tunnel transport (loopback / Unix socket): NEVER trust X-Hugo-Actor,
	// X-Hugo-Scopes, or X-Hugo-Account headers.
	if id, ok := localapi.IdentityFromContext(r.Context()); ok && id.IsOwner {
		acct := strings.TrimSpace(id.AccountID)
		if acct == "" {
			if ctxAcct, ok := ports.AccountFromContext(r.Context()); ok {
				acct = strings.TrimSpace(ctxAcct)
			}
		}
		if acct == "" {
			acct = localapi.DefaultAccountID
		}
		actor := strings.TrimSpace(id.Actor)
		if actor == "" {
			actor = localapi.LocalOwnerActor
		}
		principal := authzenforcer.Principal{Subject: actor, AccountID: acct}
		r = r.WithContext(ports.WithAccount(r.Context(), acct))
		return acct, principal, r, true
	}

	// Non-owner local caller: require Casbin enforcer and authenticated principal.
	enf, _ := h.resolveEnforcer()
	if enf == nil {
		h.logOutcome(r.Context(), "", "", "enforcer_unavailable", op)
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("authorization enforcer unavailable"))
		return "", authzenforcer.Principal{}, r, false
	}
	principal, hasPrincipal := authzenforcer.PrincipalFromContext(r.Context())
	if !hasPrincipal || strings.TrimSpace(principal.Subject) == "" || strings.TrimSpace(principal.AccountID) == "" {
		h.logOutcome(r.Context(), "", "", "unauthenticated", op)
		httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
		return "", authzenforcer.Principal{}, r, false
	}
	allowed, err := enf.Enforce(r.Context(), principal.Subject, principal.Domain(), obj, act)
	if err != nil {
		h.logOutcome(r.Context(), principal.AccountID, "", "authz_error", op)
		httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
		return "", authzenforcer.Principal{}, r, false
	}
	if !allowed {
		h.recordAuthzRefusal(r.Context(), principal, obj, act, op, "forbidden", http.StatusForbidden)
		h.logOutcome(r.Context(), principal.AccountID, "", "forbidden", op)
		httpx.ErrorContext(w, r.Context(), http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
		return "", authzenforcer.Principal{}, r, false
	}
	acct := strings.TrimSpace(principal.AccountID)
	r = r.WithContext(ports.WithAccount(r.Context(), acct))
	return acct, principal, r, true
}

func sameAccountIdentifier(principal authzenforcer.Principal, target string) bool {
	t := strings.TrimSpace(target)
	t = strings.TrimPrefix(t, authzenforcer.AccountDomainPrefix)
	t = strings.TrimSpace(t)
	if t == "" {
		return true
	}
	if principal.AccountID != "" && strings.EqualFold(t, principal.AccountID) {
		return true
	}
	if principal.AccountSlug != "" && strings.EqualFold(t, principal.AccountSlug) {
		return true
	}
	return false
}

func parseLocalScopes(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || unicode.IsSpace(r)
	})
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, strings.ToLower(s))
		}
	}
	return out
}

func localScopesPermit(scopes []string, obj, act string) bool {
	if len(scopes) == 0 {
		return false
	}
	want := strings.ToLower(obj + ":" + act)
	objWild := strings.ToLower(obj + ":*")
	for _, sc := range scopes {
		switch sc {
		case "*", "*:*", want, objWild:
			return true
		}
	}
	return false
}

func (h *Handler) recordAuthzRefusal(ctx context.Context, principal authzenforcer.Principal, obj, act, op, reason string, status int) {
	if aud := h.resolveAuthzAuditor(); aud != nil {
		_ = aud.RecordAuthzRefusal(ctx, authzenforcer.RefusalAuditEvent{
			At:        h.clock.Now().UTC(),
			AccountID: principal.AccountID,
			Actor:     principal.Subject,
			Obj:       obj,
			Act:       act,
			Operation: op,
			Target:    obj,
			Outcome:   "deny",
			Reason:    reason,
			Status:    status,
		})
	}
}

func (h *Handler) rejectCrossTenant(w http.ResponseWriter, r *http.Request, principal authzenforcer.Principal, obj, act, op string) {
	_, concrete := h.resolveEnforcer()
	h.logOutcome(r.Context(), principal.AccountID, "", "cross_tenant_denied", op)
	authzenforcer.RejectCrossTenant(w, r, principal, obj, act, h.resolveAuthzAuditor(), concrete, h.logger)
}

// withIdempotency binds Idempotency-Key strictly by
// (accountID, principal.Subject, method, path, key) and MUST only be invoked
// after Casbin authorization has succeeded.
func (h *Handler) withIdempotency(w http.ResponseWriter, r *http.Request, acct string, principal authzenforcer.Principal, fn http.HandlerFunc) {
	if h.idempotency == nil {
		fn(w, r)
		return
	}
	rawKey := r.Header.Get(httpx.HeaderIdempotencyKey)
	if rawKey == "" {
		fn(w, r)
		return
	}
	if !isValidRawIdempotencyKey(rawKey) {
		httpx.ErrorContext(
			w,
			r.Context(),
			http.StatusBadRequest,
			httpx.CodeInvalidRequest,
			httpx.Problem{
				Status:  http.StatusBadRequest,
				Code:    httpx.CodeInvalidRequest,
				Detail:  "Idempotency-Key must be 1 to 128 printable ASCII characters",
				Pointer: "/header/Idempotency-Key",
			},
		)
		return
	}

	scopedKey := scopedIdempotencyKey(acct, principal.Subject, r.Method, r.URL.Path, rawKey)
	r2 := r.Clone(ports.WithAccount(r.Context(), acct))
	r2.Header.Set(httpx.HeaderIdempotencyKey, scopedKey)
	h.idempotency.Middleware(fn).ServeHTTP(w, r2)
}

func isValidRawIdempotencyKey(raw string) bool {
	if len(raw) == 0 || len(raw) > httpx.MaxIdempotencyKeyLength {
		return false
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < 0x21 || raw[i] > 0x7e {
			return false
		}
	}
	return true
}

func scopedIdempotencyKey(acct, subject, method, path, rawKey string) string {
	sum := sha256.Sum256([]byte(acct + "\x00" + subject + "\x00" + strings.ToUpper(method) + "\x00" + path + "\x00" + rawKey))
	return "p1:" + hex.EncodeToString(sum[:])
}

func (h *Handler) resolveTx() ports.Tx {
	if h.tx != nil {
		return h.tx
	}
	if h.app != nil {
		if h.app.Tx != nil {
			return h.app.Tx
		}
		if h.app.Repos != nil {
			for _, key := range []string{"mcp_skills.store", "prodcap.store", "core.store"} {
				if raw, ok := h.app.Repos.Lookup(key); ok {
					if tx, ok := raw.(ports.Tx); ok && tx != nil {
						return tx
					}
				}
			}
		}
	}
	return nil
}

func (h *Handler) resolveDevices() ports.DeviceRepo[devices.Device] {
	if h.devices != nil {
		return h.devices
	}
	if h.app != nil && h.app.Repos != nil {
		for _, key := range []string{"devices", "devices.devices", "sync.devices", "core.devices"} {
			if raw, ok := h.app.Repos.Lookup(key); ok {
				if repo, ok := raw.(ports.DeviceRepo[devices.Device]); ok && repo != nil {
					return repo
				}
			}
		}
	}
	return nil
}

func (h *Handler) resolveBots() ports.BotRepo[bots.Bot] {
	if h.bots != nil {
		return h.bots
	}
	if h.app != nil && h.app.Repos != nil {
		for _, key := range []string{"bots", "bots.bots", "core.bots"} {
			if raw, ok := h.app.Repos.Lookup(key); ok {
				if repo, ok := raw.(ports.BotRepo[bots.Bot]); ok && repo != nil {
					return repo
				}
			}
		}
	}
	return nil
}

func (h *Handler) resolveIntegrationsTx() ports.Tx {
	if h.integrationsTx != nil {
		return h.integrationsTx
	}
	if h.app != nil && h.app.Repos != nil {
		if raw, ok := h.app.Repos.Lookup("prodcap.store"); ok {
			if tx, ok := raw.(ports.Tx); ok && tx != nil {
				return tx
			}
		}
	}
	return h.resolveTx()
}

// runInTx executes fn inside h.tx.InTx when a transaction manager is wired,
// otherwise invokes fn directly on ctx.
func (h *Handler) runInTx(ctx context.Context, fn func(txCtx context.Context) error) error {
	if tx := h.resolveTx(); tx != nil {
		return tx.InTx(ctx, fn)
	}
	return fn(ctx)
}

// runInIntegrationsTx executes CR-009 integration mutations inside the prodcap
// transaction manager when configured, falling back to h.resolveTx().
func (h *Handler) runInIntegrationsTx(ctx context.Context, fn func(txCtx context.Context) error) error {
	if tx := h.resolveIntegrationsTx(); tx != nil {
		return tx.InTx(ctx, fn)
	}
	return fn(ctx)
}

// resolveDefaultDeviceForAccount returns h.defaultDeviceID only when it is
// verified to belong to acct and is not revoked (or in localMode when no
// cloud DeviceRepo is present). Never forwards or enqueues to another tenant's device.
func (h *Handler) resolveDefaultDeviceForAccount(ctx context.Context, acct string) string {
	id := strings.TrimSpace(h.defaultDeviceID)
	if id == "" {
		return ""
	}
	repo := h.resolveDevices()
	if repo == nil {
		if h.localMode {
			return id
		}
		return ""
	}
	dev, err := repo.Get(ctx, id)
	if err != nil || dev.AccountID != acct || dev.RevokedAt != nil {
		return ""
	}
	return id
}

// validateTargetDevice ensures deviceID exists under acct and has not been
// revoked. Missing, revoked, or cross-tenant devices fail with 404 + refusal
// audit. Fails closed with 503 if the caller supplied deviceID while the device
// repository is unavailable.
func (h *Handler) validateTargetDevice(
	w http.ResponseWriter,
	r *http.Request,
	acct string,
	principal authzenforcer.Principal,
	deviceID string,
	obj, act, op string,
) bool {
	id := strings.TrimSpace(deviceID)
	if id == "" {
		return true
	}
	if !isValidULID(id) {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/device_id", Message: "device_id must be a 26-character Crockford Base32 ULID"})
		return false
	}
	repo := h.resolveDevices()
	if repo == nil {
		h.logOutcome(r.Context(), acct, "", "device_store_unavailable", op)
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("device store unavailable"))
		return false
	}
	dev, err := repo.Get(r.Context(), id)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.rejectCrossTenant(w, r, principal, obj, act, op)
			return false
		}
		h.logOutcome(r.Context(), acct, "", "device_lookup_error", op)
		httpx.FromError(w, r, err)
		return false
	}
	if dev.AccountID != acct || dev.RevokedAt != nil {
		h.rejectCrossTenant(w, r, principal, obj, act, op)
		return false
	}
	return true
}

// validateTargetBot ensures botID exists under acct and is not deleted.
// Missing, deleted, or cross-tenant bots fail with 404 + refusal audit. Fails
// closed with 503 if botID is supplied while the bot repository is unavailable.
func (h *Handler) validateTargetBot(
	w http.ResponseWriter,
	r *http.Request,
	acct string,
	principal authzenforcer.Principal,
	botID string,
	fieldPtr string,
	obj, act, op string,
) bool {
	id := strings.TrimSpace(botID)
	if id == "" {
		return true
	}
	if !isValidULID(id) {
		if fieldPtr == "" {
			fieldPtr = "/bot_id"
		}
		httpx.FromError(w, r, &httpx.FieldError{Field: fieldPtr, Message: "bot_id must be a 26-character Crockford Base32 ULID"})
		return false
	}
	repo := h.resolveBots()
	if repo == nil {
		h.logOutcome(r.Context(), acct, id, "bot_store_unavailable", op)
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("bot store unavailable"))
		return false
	}
	bot, err := repo.Get(r.Context(), id)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.rejectCrossTenant(w, r, principal, obj, act, op)
			return false
		}
		h.logOutcome(r.Context(), acct, id, "bot_lookup_error", op)
		httpx.FromError(w, r, err)
		return false
	}
	if bot.AccountID != acct || bot.DeletedAt != nil {
		h.rejectCrossTenant(w, r, principal, obj, act, op)
		return false
	}
	return true
}

// validateTenantSecretRef validates that raw is strictly a tenant-scoped
// `vault:` or `secret:` reference belonging to acct. Process-global/host-global
// schemes (`env:`, `gsm:`, `keychain:`), plaintext secrets, placeholders
// (`${...}`), path traversal, and cross-tenant prefixes are rejected.
func validateTenantSecretRef(acct, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("secret reference must not be empty")
	}
	if strings.Contains(trimmed, "${") || strings.ContainsAny(trimmed, " \t\r\n") {
		return "", errors.New("secret reference must not contain placeholders or whitespace")
	}

	schemeRaw, key, ok := strings.Cut(trimmed, ":")
	if !ok || key == "" {
		return "", errors.New("plaintext secrets are forbidden; value must be a tenant-scoped vault: or secret: reference")
	}
	scheme := strings.ToLower(strings.TrimSpace(schemeRaw))
	switch scheme {
	case "vault", "secret":
	case "env", "gsm", "keychain":
		return "", fmt.Errorf("scheme %q is forbidden in tenant MCP configuration; use a tenant-scoped vault: or secret: reference", scheme)
	default:
		return "", fmt.Errorf("unsupported secret reference scheme %q; use a tenant-scoped vault: or secret: reference", scheme)
	}

	if strings.HasPrefix(key, "/") || strings.HasSuffix(key, "/") || strings.Contains(key, "..") || strings.Contains(key, "//") {
		return "", errors.New("invalid secret reference path")
	}
	for _, r := range key {
		if unicode.IsControl(r) || unicode.IsSpace(r) || r == ':' {
			return "", errors.New("invalid character in secret reference")
		}
	}

	// Optional explicit tenant prefix: "<acct>/<name>". If a slash is present,
	// its leading segment MUST match acct (preventing cross-tenant vault reads).
	if seg, rest, hasSlash := strings.Cut(key, "/"); hasSlash {
		if rest == "" {
			return "", errors.New("secret name must not be empty")
		}
		if seg != acct {
			return "", errors.New("secret reference must belong to the caller's tenant account")
		}
		return scheme + ":" + acct + "/" + rest, nil
	}
	return scheme + ":" + acct + "/" + key, nil
}

// tenantScopedSecrets wraps a ports.Secrets backend so tenant MCP/OAuth
// operations can NEVER access unscoped env:, gsm:, or cross-tenant keychain:
// entries from the cloud process environment.
type tenantScopedSecrets struct {
	inner ports.Secrets
}

func wrapTenantSecrets(inner ports.Secrets) ports.Secrets {
	if inner == nil {
		return nil
	}
	if ts, ok := inner.(*tenantScopedSecrets); ok {
		return ts
	}
	return &tenantScopedSecrets{inner: inner}
}

func (s *tenantScopedSecrets) allowRef(ctx context.Context, ref string) (canonical, mapped string, ok bool) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil || strings.TrimSpace(acct) == "" {
		return "", "", false
	}
	trimmed := strings.TrimSpace(ref)
	// 1. Internal MCP OAuth token records scoped strictly to this tenant account:
	//    "keychain:mcp/oauth/<acct>/<serverID>"
	oauthPrefix := "keychain:mcp/oauth/" + acct + "/"
	if strings.HasPrefix(trimmed, oauthPrefix) {
		rest := strings.TrimPrefix(trimmed, oauthPrefix)
		if rest != "" && !strings.Contains(rest, "/") && !strings.Contains(rest, "..") {
			return trimmed, trimmed, true
		}
		return "", "", false
	}
	// 2. Tenant-scoped vault: / secret: credentials belonging strictly to acct.
	//    Always resolve only tenant-prefixed canonical or tenant-isolated mapped
	//    refs — never pass unscoped refs to s.inner.
	if canon, err := validateTenantSecretRef(acct, trimmed); err == nil {
		scheme, rest, _ := strings.Cut(canon, ":")
		name := strings.TrimPrefix(rest, acct+"/")
		return canon, "keychain:tenant/" + acct + "/" + scheme + "/" + name, true
	}
	return "", "", false
}

func (s *tenantScopedSecrets) Get(ctx context.Context, ref string) (string, error) {
	if s == nil || s.inner == nil {
		return "", errSecretsUnavailable
	}
	canonical, mapped, ok := s.allowRef(ctx, ref)
	if !ok {
		return "", ports.ErrInvalidSecretRef
	}
	if val, err := s.inner.Get(ctx, canonical); err == nil {
		return val, nil
	} else if mapped != canonical {
		return s.inner.Get(ctx, mapped)
	} else {
		return "", err
	}
}

type oauthCallbackScopeKey struct{}

func withOAuthCallbackScope(ctx context.Context) context.Context {
	return context.WithValue(ctx, oauthCallbackScopeKey{}, true)
}

func isOAuthCallbackScope(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(oauthCallbackScopeKey{}).(bool)
	return v
}

func isValidOAuthTokenRef(ref string) bool {
	trimmed := strings.TrimSpace(ref)
	const prefix = "keychain:mcp/oauth/"
	if !strings.HasPrefix(trimmed, prefix) {
		return false
	}
	rest := strings.TrimPrefix(trimmed, prefix)
	acctSeg, srvSeg, ok := strings.Cut(rest, "/")
	if !ok || acctSeg == "" || srvSeg == "" || strings.Contains(srvSeg, "/") {
		return false
	}
	for _, seg := range []string{acctSeg, srvSeg} {
		if seg == "." || seg == ".." || strings.Contains(seg, "..") {
			return false
		}
		for _, r := range seg {
			if unicode.IsControl(r) || unicode.IsSpace(r) || r == ':' {
				return false
			}
		}
	}
	return true
}

func (h *Handler) recordOAuthStateAccount(state, acct string, expiresAt time.Time) {
	if strings.TrimSpace(state) == "" || strings.TrimSpace(acct) == "" {
		return
	}
	now := h.clock.Now().UTC()
	h.metaMu.Lock()
	defer h.metaMu.Unlock()
	if h.oauthStateAcct == nil {
		h.oauthStateAcct = make(map[string]oauthStateEntry)
	}
	for k, v := range h.oauthStateAcct {
		if !v.expiresAt.IsZero() && now.After(v.expiresAt) {
			delete(h.oauthStateAcct, k)
		}
	}
	h.oauthStateAcct[state] = oauthStateEntry{accountID: acct, expiresAt: expiresAt}
}

func (h *Handler) consumeOAuthStateAccount(state string) (string, bool) {
	if strings.TrimSpace(state) == "" {
		return "", false
	}
	h.metaMu.Lock()
	defer h.metaMu.Unlock()
	entry, ok := h.oauthStateAcct[state]
	if !ok {
		return "", false
	}
	delete(h.oauthStateAcct, state)
	if !entry.expiresAt.IsZero() && h.clock.Now().UTC().After(entry.expiresAt) {
		return "", false
	}
	return entry.accountID, true
}

func (s *tenantScopedSecrets) Put(ctx context.Context, ref, value string) error {
	if s == nil || s.inner == nil {
		return errSecretsUnavailable
	}
	canonical, mapped, ok := s.allowRef(ctx, ref)
	if !ok {
		// Public OAuth callback writes the single-use server OAuth token after
		// state verification inside FlowManager.HandleCallback. Only strictly
		// shaped keychain:mcp/oauth/<acct>/<serverID> writes are permitted here.
		if isOAuthCallbackScope(ctx) && isValidOAuthTokenRef(ref) {
			return s.inner.Put(ctx, strings.TrimSpace(ref), value)
		}
		return ports.ErrInvalidSecretRef
	}
	if mapped != canonical {
		if err := s.inner.Put(ctx, mapped, value); err == nil {
			return nil
		}
	}
	return s.inner.Put(ctx, canonical, value)
}

func (h *Handler) resolveTenantSecret(ctx context.Context, acct, canonicalRef string) (string, error) {
	if h.secrets == nil {
		return "", errSecretsUnavailable
	}
	acctCtx := ports.WithAccount(ctx, acct)
	return h.secrets.Get(acctCtx, canonicalRef)
}

// loadServerMeta reconstructs serverSecretMeta from memory or, on cache miss
// (such as after a process restart), from persisted mcp_gateway_connections.
func (h *Handler) loadServerMeta(ctx context.Context, acct, serverID string) serverSecretMeta {
	h.metaMu.RLock()
	meta, ok := h.metaByID[serverID]
	h.metaMu.RUnlock()
	if ok && meta.accountID == acct {
		return cloneServerSecretMeta(meta)
	}

	loaded := serverSecretMeta{accountID: acct}
	if h.gatewayConnections != nil && strings.TrimSpace(serverID) != "" {
		conn, err := h.gatewayConnections.Get(ports.WithAccount(ctx, acct), serverID)
		if err == nil && conn.AccountID == acct {
			var persisted persistedServerMeta
			if len(conn.TokenCiphertext) > 0 && json.Unmarshal(conn.TokenCiphertext, &persisted) == nil {
				loaded.envRefs = cloneStringMap(persisted.EnvRefs)
				loaded.headerRefs = cloneStringMap(persisted.HeaderRefs)
				loaded.envKeys = sortedMapKeys(loaded.envRefs)
				loaded.headerKeys = sortedMapKeys(loaded.headerRefs)
				loaded.domain = normalizeDomain(persisted.Domain)
				loaded.connectorID = strings.TrimSpace(persisted.ConnectorID)
				loaded.oauthConnected = persisted.OAuthConnected
			}
			if strings.EqualFold(strings.TrimSpace(conn.Status), gatewayMetaStatusConnected) {
				loaded.oauthConnected = true
			}
			if conn.ExpiresAt != nil {
				exp := conn.ExpiresAt.UTC()
				loaded.oauthExpiresAt = &exp
			}
			h.recordServerMeta(serverID, loaded)
		}
	}
	return cloneServerSecretMeta(loaded)
}

func (h *Handler) persistServerMetaTx(txCtx context.Context, acct, serverID string, meta serverSecretMeta, expiresAt *time.Time) error {
	if h.gatewayConnections == nil {
		return nil
	}
	// Delete any stale companion metadata row when all metadata is cleared and
	// OAuth is not connected so cleared refs never resurrect across restarts.
	if len(meta.envRefs) == 0 && len(meta.headerRefs) == 0 && meta.domain == "" && meta.connectorID == "" && !meta.oauthConnected {
		return h.deleteServerMetaTx(txCtx, acct, serverID)
	}
	payload, err := json.Marshal(persistedServerMeta{
		EnvRefs:        meta.envRefs,
		HeaderRefs:     meta.headerRefs,
		Domain:         meta.domain,
		ConnectorID:    meta.connectorID,
		OAuthConnected: meta.oauthConnected,
	})
	if err != nil {
		return err
	}
	status := gatewayMetaStatusConfigured
	if meta.oauthConnected {
		status = gatewayMetaStatusConnected
	}
	return h.gatewayConnections.Put(ports.WithAccount(txCtx, acct), mcpskills.MCPGatewayConnection{
		ID:              serverID,
		AccountID:       acct,
		ServerID:        serverID,
		TokenCiphertext: payload,
		ExpiresAt:       expiresAt,
		Status:          status,
	})
}

func (h *Handler) deleteServerMetaTx(txCtx context.Context, acct, serverID string) error {
	if h.gatewayConnections == nil {
		return nil
	}
	err := h.gatewayConnections.Delete(ports.WithAccount(txCtx, acct), serverID)
	if err != nil && !errors.Is(err, ports.ErrNotFound) {
		return err
	}
	return nil
}

func cloneServerSecretMeta(m serverSecretMeta) serverSecretMeta {
	var exp *time.Time
	if m.oauthExpiresAt != nil {
		t := m.oauthExpiresAt.UTC()
		exp = &t
	}
	return serverSecretMeta{
		accountID:      m.accountID,
		envRefs:        cloneStringMap(m.envRefs),
		headerRefs:     cloneStringMap(m.headerRefs),
		envKeys:        slices.Clone(m.envKeys),
		headerKeys:     slices.Clone(m.headerKeys),
		domain:         m.domain,
		connectorID:    m.connectorID,
		oauthConnected: m.oauthConnected,
		oauthExpiresAt: exp,
	}
}

func cloneStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// --- Secret scrubbing for URL query parameters & pasted CLI args ---

var secretQueryParamKeys = map[string]struct{}{
	"api_key":       {},
	"apikey":        {},
	"api-key":       {},
	"token":         {},
	"access_token":  {},
	"refresh_token": {},
	"id_token":      {},
	"auth":          {},
	"auth_token":    {},
	"authorization": {},
	"bearer":        {},
	"secret":        {},
	"client_secret": {},
	"password":      {},
	"passwd":        {},
	"pwd":           {},
	"key":           {},
	"private_key":   {},
	"sig":           {},
	"signature":     {},
}

var secretFlagNames = map[string]struct{}{
	"--token":         {},
	"--access-token":  {},
	"--refresh-token": {},
	"--api-key":       {},
	"--apikey":        {},
	"--api_key":       {},
	"--secret":        {},
	"--client-secret": {},
	"--password":      {},
	"--passwd":        {},
	"--auth":          {},
	"--authorization": {},
	"--bearer":        {},
	"--key":           {},
	"--pat":           {},
	"-t":              {},
	"-p":              {},
}

var knownSecretValuePrefixes = []string{
	"sk-",
	"sk_live_",
	"sk_test_",
	"rk_live_",
	"rk_test_",
	"ghp_",
	"gho_",
	"ghu_",
	"ghs_",
	"github_pat_",
	"xoxb-",
	"xoxp-",
	"xoxa-",
	"xoxr-",
	"aiza",
	"akia",
	"asia",
	"eyj",
	"glpat-",
	"npm_",
	"pypi-",
	"lin_api_",
}

func looksLikeSecretLiteral(v string) bool {
	trimmed := strings.TrimSpace(v)
	if trimmed == "" {
		return false
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "vault:") || strings.HasPrefix(lower, "secret:") {
		return false
	}
	if strings.HasPrefix(lower, "bearer ") {
		return true
	}
	for _, pfx := range knownSecretValuePrefixes {
		if strings.HasPrefix(lower, pfx) && len(trimmed) >= len(pfx)+4 {
			return true
		}
	}
	return false
}

func isSecretKeyName(key string) bool {
	norm := strings.ToLower(strings.TrimSpace(key))
	if _, exact := secretQueryParamKeys[norm]; exact {
		return true
	}
	for _, kw := range []string{"secret", "token", "password", "passwd", "apikey", "api_key", "api-key", "authorization", "private_key"} {
		if strings.Contains(norm, kw) {
			return true
		}
	}
	return false
}

// validateURLNoInlineSecrets rejects remote MCP URLs containing embedded
// userinfo or secret-bearing query parameters.
func validateURLNoInlineSecrets(rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return &httpx.FieldError{Field: "/url", Message: "url must be a valid http or https URL"}
	}
	if u.User != nil {
		return &httpx.FieldError{Field: "/url", Message: "url must not embed credentials in userinfo"}
	}
	for k, vals := range u.Query() {
		if isSecretKeyName(k) {
			return &httpx.FieldError{Field: "/url", Message: "url must not embed credentials in query parameters"}
		}
		for _, v := range vals {
			if looksLikeSecretLiteral(v) {
				return &httpx.FieldError{Field: "/url", Message: "url must not embed secret tokens in query parameters"}
			}
		}
	}
	if frag := strings.TrimSpace(u.Fragment); frag != "" {
		if looksLikeSecretLiteral(frag) {
			return &httpx.FieldError{Field: "/url", Message: "url must not embed credentials in fragment"}
		}
		if fv, fErr := url.ParseQuery(frag); fErr == nil {
			for k, vals := range fv {
				if isSecretKeyName(k) {
					return &httpx.FieldError{Field: "/url", Message: "url must not embed credentials in fragment"}
				}
				for _, v := range vals {
					if looksLikeSecretLiteral(v) {
						return &httpx.FieldError{Field: "/url", Message: "url must not embed secret tokens in fragment"}
					}
				}
			}
		}
	}
	return nil
}

// scrubPasteArgs redacts literal secrets passed via CLI flags, headers,
// KEY=value pairs, or standalone token prefixes in parsed MCP args.
func scrubPasteArgs(args []string) ([]string, []string) {
	if len(args) == 0 {
		return nil, nil
	}
	out := make([]string, len(args))
	copy(out, args)
	var warnings []string
	redactedAny := false

	for i := 0; i < len(out); i++ {
		arg := out[i]
		lower := strings.ToLower(strings.TrimSpace(arg))

		// Case 1: --flag=value, --header=Name: Value, or KEY=value
		if eq := strings.IndexByte(arg, '='); eq > 0 {
			lhs := strings.TrimSpace(arg[:eq])
			rhs := strings.TrimSpace(arg[eq+1:])
			lhsLower := strings.ToLower(lhs)
			if lhsLower == "-h" || lhsLower == "--header" {
				if colon := strings.IndexByte(rhs, ':'); colon > 0 {
					hName := strings.TrimSpace(rhs[:colon])
					hVal := strings.TrimSpace(rhs[colon+1:])
					if isSecretKeyName(hName) || looksLikeSecretLiteral(hVal) {
						out[i] = lhs + "=" + hName + ": [REDACTED]"
						redactedAny = true
						continue
					}
				}
			}
			_, isSecretFlag := secretFlagNames[lhsLower]
			if isSecretFlag || isSecretKeyName(strings.TrimLeft(lhsLower, "-")) || looksLikeSecretLiteral(rhs) {
				out[i] = lhs + "=[REDACTED]"
				redactedAny = true
				continue
			}
		}

		// Case 2: --header / -H "Authorization: Bearer ..."
		if (lower == "-h" || lower == "--header") && i+1 < len(out) {
			hdr := out[i+1]
			if colon := strings.IndexByte(hdr, ':'); colon > 0 {
				hName := strings.TrimSpace(hdr[:colon])
				hVal := strings.TrimSpace(hdr[colon+1:])
				if isSecretKeyName(hName) || looksLikeSecretLiteral(hVal) {
					out[i+1] = hName + ": [REDACTED]"
					redactedAny = true
					i++
					continue
				}
			}
		}

		// Case 3: --token <val> / --api-key <val>
		if _, isSecretFlag := secretFlagNames[lower]; isSecretFlag && i+1 < len(out) {
			next := strings.TrimSpace(out[i+1])
			if next != "" && !strings.HasPrefix(next, "-") {
				out[i+1] = "[REDACTED]"
				redactedAny = true
				i++
				continue
			}
		}

		// Case 4: standalone token literal or URL with embedded secrets.
		if looksLikeSecretLiteral(arg) {
			out[i] = "[REDACTED]"
			redactedAny = true
			continue
		}
		if strings.Contains(arg, "://") {
			if scrubbed, changed := scrubURLForDraft(arg); changed {
				out[i] = scrubbed
				redactedAny = true
			}
		}
	}

	if redactedAny {
		warnings = append(warnings, "literal secret values in args were redacted; pass tenant-scoped vault: or secret: references via env/headers instead")
	}
	return out, warnings
}

func scrubURLForDraft(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return raw, false
	}
	changed := u.User != nil || u.RawQuery != "" || u.Fragment != ""
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), changed
}

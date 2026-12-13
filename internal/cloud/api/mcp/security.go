package mcp

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/mcp/registry"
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
	DomainExplicit bool              `json:"domain_explicit,omitempty"`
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

	// Reject any cross-tenant account mismatch in context, X-Hugo-Account header,
	// or query params account_id / account (matching authzenforcer.DefaultTargetAccountResolver).
	if !requestTargetMatchesPrincipal(r, principal) {
		h.rejectCrossTenant(w, r, principal, obj, act, op)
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
	ctx := authzenforcer.WithPrincipal(ports.WithAccount(r.Context(), acct), principal)
	r = r.WithContext(ctx)
	return acct, principal, r, true
}

// authorizeLocal handles hugod local-mode requests:
//   - Always fails closed when no Casbin enforcer is wired (never fails open on
//     TransportTunnel or loopback/Unix socket, and never bypasses Casbin via
//     IsOwner or role checks in code).
//   - Only trusts X-Hugo-Actor / X-Hugo-Scopes / X-Hugo-Account over verified
//     botapp.TransportTunnel streams; ignores spoofed X-Hugo-* headers on
//     loopback / Unix socket.
//   - Attaches both ports.WithAccount and authzenforcer.WithPrincipal onto the
//     returned request context so downstream audit and policy attribution
//     preserve the authenticated actor.
func (h *Handler) authorizeLocal(w http.ResponseWriter, r *http.Request, obj, act, op string) (string, authzenforcer.Principal, *http.Request, bool) {
	enf, _ := h.resolveEnforcer()
	if enf == nil {
		h.logOutcome(r.Context(), "", "", "enforcer_unavailable", op)
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("authorization enforcer unavailable"))
		return "", authzenforcer.Principal{}, r, false
	}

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
		if strings.HasPrefix(acct, authzenforcer.AccountDomainPrefix) {
			trimmed := strings.TrimSpace(strings.TrimPrefix(acct, authzenforcer.AccountDomainPrefix))
			if trimmed == "" {
				h.rejectCrossTenant(w, r, authzenforcer.Principal{Subject: actor, AccountID: acct}, obj, act, op)
				return "", authzenforcer.Principal{}, r, false
			}
			acct = trimmed
		}

		principal := authzenforcer.Principal{
			Subject:   actor,
			AccountID: acct,
		}
		if !sameAccountIdentifier(principal, ctxAcct) ||
			!sameAccountIdentifier(principal, idAcct) ||
			!sameAccountIdentifier(principal, hdrAcct) ||
			!requestTargetMatchesPrincipal(r, principal) {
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

		ctx := authzenforcer.WithPrincipal(ports.WithAccount(r.Context(), acct), principal)
		r = r.WithContext(ctx)
		return acct, principal, r, true
	}

	// Non-tunnel transport (loopback / Unix socket): NEVER trust X-Hugo-Actor,
	// X-Hugo-Scopes, or X-Hugo-Account headers, and NEVER bypass Casbin.
	principal, hasPrincipal := authzenforcer.PrincipalFromContext(r.Context())
	if !hasPrincipal || strings.TrimSpace(principal.Subject) == "" || strings.TrimSpace(principal.AccountID) == "" {
		if id, ok := localapi.IdentityFromContext(r.Context()); ok && strings.TrimSpace(id.Actor) != "" {
			acct := strings.TrimSpace(id.AccountID)
			if acct == "" {
				if ctxAcct, ok := ports.AccountFromContext(r.Context()); ok {
					acct = strings.TrimSpace(ctxAcct)
				}
			}
			if acct == "" {
				acct = localapi.DefaultAccountID
			}
			principal = authzenforcer.Principal{
				Subject:   strings.TrimSpace(id.Actor),
				AccountID: acct,
			}
			hasPrincipal = true
		}
	}
	if !hasPrincipal || strings.TrimSpace(principal.Subject) == "" || strings.TrimSpace(principal.AccountID) == "" {
		h.logOutcome(r.Context(), "", "", "unauthenticated", op)
		httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
		return "", authzenforcer.Principal{}, r, false
	}

	if ctxAcct, ok := ports.AccountFromContext(r.Context()); ok && strings.TrimSpace(ctxAcct) != "" {
		if !sameAccountIdentifier(principal, ctxAcct) {
			h.rejectCrossTenant(w, r, principal, obj, act, op)
			return "", authzenforcer.Principal{}, r, false
		}
	}
	if r.URL != nil {
		q := r.URL.Query()
		if !sameAccountIdentifier(principal, q.Get("account_id")) || !sameAccountIdentifier(principal, q.Get("account")) {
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
	ctx := authzenforcer.WithPrincipal(ports.WithAccount(r.Context(), acct), principal)
	r = r.WithContext(ctx)
	return acct, principal, r, true
}

func requestTargetMatchesPrincipal(r *http.Request, principal authzenforcer.Principal) bool {
	if r == nil {
		return true
	}
	if ctxAcct, ok := ports.AccountFromContext(r.Context()); ok && !sameAccountIdentifier(principal, ctxAcct) {
		return false
	}
	if !sameAccountIdentifier(principal, r.Header.Get(headerTargetAccount)) {
		return false
	}
	if r.URL != nil {
		q := r.URL.Query()
		if !sameAccountIdentifier(principal, q.Get("account_id")) {
			return false
		}
		if !sameAccountIdentifier(principal, q.Get("account")) {
			return false
		}
	}
	return true
}

func sameAccountIdentifier(principal authzenforcer.Principal, target string) bool {
	raw := strings.TrimSpace(target)
	if raw == "" {
		return true
	}
	t := raw
	if strings.HasPrefix(t, authzenforcer.AccountDomainPrefix) {
		t = strings.TrimSpace(strings.TrimPrefix(t, authzenforcer.AccountDomainPrefix))
		if t == "" {
			return false
		}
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
		for _, key := range []string{"devices", "devices.devices", "sync.devices", "core.devices", "devices.store", "sync.store"} {
			if raw, ok := h.app.Repos.Lookup(key); ok {
				if repo, ok := raw.(ports.DeviceRepo[devices.Device]); ok && repo != nil {
					return repo
				}
				if store, ok := raw.(*devices.Store); ok && store != nil && store.Devices != nil {
					return store.Devices
				}
			}
		}
	}
	return nil
}

func (h *Handler) resolveBotLeases() ports.BotLeaseRepo[devices.BotLease] {
	if h.botLeases != nil {
		return h.botLeases
	}
	if h.app != nil && h.app.Repos != nil {
		for _, key := range []string{"bot_leases", "devices.bot_leases", "sync.bot_leases", "core.bot_leases", "devices.store", "sync.store"} {
			if raw, ok := h.app.Repos.Lookup(key); ok {
				if repo, ok := raw.(ports.BotLeaseRepo[devices.BotLease]); ok && repo != nil {
					return repo
				}
				if store, ok := raw.(*devices.Store); ok && store != nil && store.BotLeases != nil {
					return store.BotLeases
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

// resolveActiveDevicesForAccount resolves active unrevoked target device IDs
// for acct in deterministic priority order:
//  1. Active bot_leases (fence >= 1 && expires_at > now) matching botID (when
//     botID != ""), joined with unrevoked devices belonging to acct.
//  2. Other active bot_leases for acct joined with unrevoked devices.
//  3. Remaining unrevoked paired devices for acct from ports.DeviceRepo
//     (ordered by LastSeenAt desc, then ID asc).
//  4. Static h.defaultDeviceID only when verified to belong to acct and not
//     revoked (or in localMode when no DeviceRepo is configured).
func (h *Handler) resolveActiveDevicesForAccount(ctx context.Context, acct, botID string) []string {
	acct = strings.TrimSpace(acct)
	botID = strings.TrimSpace(botID)
	if acct == "" {
		return nil
	}
	acctCtx := ports.WithAccount(ctx, acct)
	now := h.clock.Now().UTC()

	devRepo := h.resolveDevices()
	unrevokedByID := make(map[string]devices.Device)
	var pairedDevices []devices.Device
	if devRepo != nil {
		var cursor string
		seenCursors := make(map[string]struct{})
		for {
			page, err := devRepo.List(acctCtx, ports.ListOpts{Limit: 100, Cursor: cursor})
			if err != nil {
				break
			}
			for _, dev := range page.Items {
				if dev.AccountID != acct || dev.RevokedAt != nil || strings.TrimSpace(dev.ID) == "" {
					continue
				}
				if _, dup := unrevokedByID[dev.ID]; !dup {
					unrevokedByID[dev.ID] = dev
					pairedDevices = append(pairedDevices, dev)
				}
			}
			if page.NextCursor == "" {
				break
			}
			if _, dup := seenCursors[page.NextCursor]; dup {
				break
			}
			seenCursors[page.NextCursor] = struct{}{}
			cursor = page.NextCursor
		}
		sort.Slice(pairedDevices, func(i, j int) bool {
			li, lj := pairedDevices[i].LastSeenAt, pairedDevices[j].LastSeenAt
			switch {
			case li != nil && lj != nil && !li.Equal(*lj):
				return li.After(*lj)
			case li != nil && lj == nil:
				return true
			case li == nil && lj != nil:
				return false
			default:
				return pairedDevices[i].ID < pairedDevices[j].ID
			}
		})
	}

	var matchedLeases []devices.BotLease
	var otherLeases []devices.BotLease
	if leaseRepo := h.resolveBotLeases(); leaseRepo != nil {
		var cursor string
		seenCursors := make(map[string]struct{})
		for {
			page, err := leaseRepo.List(acctCtx, ports.ListOpts{Limit: 100, Cursor: cursor})
			if err != nil {
				break
			}
			for _, lease := range page.Items {
				if lease.AccountID != acct || lease.Fence < 1 || !lease.ExpiresAt.After(now) {
					continue
				}
				devID := strings.TrimSpace(lease.DeviceID)
				if devID == "" {
					continue
				}
				// Join with unrevoked devices whenever DeviceRepo is available so
				// revoked or cross-tenant devices can never be selected via a lease.
				if devRepo != nil {
					if _, ok := unrevokedByID[devID]; !ok {
						continue
					}
				}
				if botID != "" && strings.TrimSpace(lease.BotID) == botID {
					matchedLeases = append(matchedLeases, lease)
				} else {
					otherLeases = append(otherLeases, lease)
				}
			}
			if page.NextCursor == "" {
				break
			}
			if _, dup := seenCursors[page.NextCursor]; dup {
				break
			}
			seenCursors[page.NextCursor] = struct{}{}
			cursor = page.NextCursor
		}
		sortLeases := func(list []devices.BotLease) {
			sort.Slice(list, func(i, j int) bool {
				if list[i].Fence != list[j].Fence {
					return list[i].Fence > list[j].Fence
				}
				if !list[i].ExpiresAt.Equal(list[j].ExpiresAt) {
					return list[i].ExpiresAt.After(list[j].ExpiresAt)
				}
				return list[i].DeviceID < list[j].DeviceID
			})
		}
		sortLeases(matchedLeases)
		sortLeases(otherLeases)
	}

	seen := make(map[string]struct{})
	out := make([]string, 0, len(matchedLeases)+len(otherLeases)+len(pairedDevices)+1)
	appendUnique := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if _, dup := seen[id]; dup {
			return
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}

	for _, l := range matchedLeases {
		appendUnique(l.DeviceID)
	}
	for _, l := range otherLeases {
		appendUnique(l.DeviceID)
	}
	for _, dev := range pairedDevices {
		appendUnique(dev.ID)
	}

	if defID := h.resolveDefaultDeviceForAccount(acctCtx, acct); defID != "" {
		appendUnique(defID)
	}
	return out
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

// enqueueCommandsToDevices enqueues cmdType/payload to every device in targets
// strictly OUTSIDE any store SQL transaction so single-connection SQLite pools
// never deadlock across distinct store tx context keys.
func (h *Handler) enqueueCommandsToDevices(ctx context.Context, targets []string, cmdType string, payload []byte) (bool, error) {
	if h.commands == nil || len(targets) == 0 {
		return false, nil
	}
	queued := false
	for _, devID := range targets {
		if strings.TrimSpace(devID) == "" {
			continue
		}
		if _, err := h.commands.Enqueue(ctx, devID, cmdType, payload); err != nil {
			return queued, err
		}
		queued = true
	}
	return queued, nil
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

func validateSecretAccountID(acct string) error {
	if acct == "" || acct != strings.TrimSpace(acct) {
		return errors.New("account id must be non-empty without surrounding whitespace")
	}
	if acct == "." || acct == ".." {
		return errors.New("account id must not be a relative path segment")
	}
	for _, r := range acct {
		if r == '/' || r == '\\' || r == '%' || r == ':' || unicode.IsSpace(r) || unicode.IsControl(r) {
			return errors.New("invalid character in account id")
		}
	}
	return nil
}

func validateSecretSegment(seg string) error {
	if seg == "" || seg == "." || seg == ".." {
		return errors.New("invalid secret reference path segment")
	}
	lower := strings.ToLower(seg)
	if strings.Contains(lower, "%2f") || strings.Contains(lower, "%2e") || strings.Contains(lower, "%5c") {
		return errors.New("percent-encoded path separators are forbidden in secret reference")
	}
	for _, r := range seg {
		if r == '/' || r == '\\' || r == '%' || r == ':' || unicode.IsSpace(r) || unicode.IsControl(r) {
			return errors.New("invalid character in secret reference")
		}
	}
	return nil
}

func validateSecretKeyPath(key string) error {
	if key == "" || strings.HasPrefix(key, "/") || strings.HasSuffix(key, "/") || strings.Contains(key, "//") {
		return errors.New("invalid secret reference path")
	}
	for _, seg := range strings.Split(key, "/") {
		if err := validateSecretSegment(seg); err != nil {
			return err
		}
	}
	return nil
}

// validateTenantSecretRef validates that raw is strictly a tenant-safe secret
// reference belonging to acct:
//   - vault:<key> or vault:<acct>/<key>
//   - secret:<key> or secret:<acct>/<key>
//   - gsm:<acct>/<key> (explicit tenant prefix REQUIRED; platform/unscoped gsm:<key> rejected)
//   - keychain:tenant/<acct>/(vault|secret)/<name> or keychain:tenants/<acct>/(vault|secret)/<name>
//     (already-translated tenant refs, accepted idempotently regardless of allowLocalKeychain
//     so cloud/gateway command appliers can re-validate translated payloads safely)
//   - keychain:mcp/servers/<name> or keychain:mcp/user/<name> ONLY when allowLocalKeychain
//     is true (explicit MCP user keychain allowlist — never exposing hugod/, hugo/, engine/,
//     mcp/oauth/, or bare root keys).
//
// Process-global env: refs, plaintext secrets, placeholders (${...}), path
// traversal (., .., \, %2f, %2e, %5c), and cross-tenant prefixes are always rejected.
func validateTenantSecretRef(acct, raw string, allowLocalKeychain bool) (string, error) {
	if err := validateSecretAccountID(acct); err != nil {
		return "", err
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("secret reference must not be empty")
	}
	if strings.Contains(trimmed, "${") || strings.ContainsAny(trimmed, " \t\r\n") {
		return "", errors.New("secret reference must not contain placeholders or whitespace")
	}

	schemeRaw, key, ok := strings.Cut(trimmed, ":")
	if !ok || key == "" {
		return "", errors.New("plaintext secrets are forbidden; value must be a tenant-scoped secret reference")
	}
	if err := validateSecretKeyPath(key); err != nil {
		return "", err
	}

	scheme := strings.ToLower(strings.TrimSpace(schemeRaw))
	switch scheme {
	case "vault", "secret":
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

	case "gsm":
		// GSM refs MUST explicitly start with "<acct>/" so tenant configs can
		// never access platform/cloud-wide secrets like gsm:CLOUD_MASTER_KEY.
		seg, rest, hasSlash := strings.Cut(key, "/")
		if !hasSlash || rest == "" || seg != acct {
			return "", errors.New("gsm secret reference must be tenant-scoped as gsm:<account_id>/<name>")
		}
		return "gsm:" + acct + "/" + rest, nil

	case "keychain":
		// 1. Check already-translated tenant-scoped refs FIRST (before allowLocalKeychain)
		//    so cloud/gateway appliers re-validating translated configs succeed idempotently
		//    while strictly rejecting cross-tenant account segments.
		lowerKey := strings.ToLower(key)
		if strings.HasPrefix(lowerKey, "tenant/") || strings.HasPrefix(lowerKey, "tenants/") {
			if !strings.HasPrefix(key, "tenant/") && !strings.HasPrefix(key, "tenants/") {
				return "", errors.New("tenant keychain reference must use lowercase tenant/ or tenants/ prefix")
			}
			_, afterPrefix, _ := strings.Cut(key, "/")
			tenantSeg, rest, hasSlash := strings.Cut(afterPrefix, "/")
			if !hasSlash || rest == "" || tenantSeg != acct {
				return "", errors.New("tenant keychain reference must belong to the caller's tenant account")
			}
			subScheme, name, hasScheme := strings.Cut(rest, "/")
			if !hasScheme || (subScheme != "vault" && subScheme != "secret") || name == "" {
				return "", errors.New("tenant keychain reference must be scoped under vault/ or secret/")
			}
			return "keychain:" + key, nil
		}

		// 2. Local MCP user keychain refs are permitted ONLY on host/computer
		//    placements and ONLY under explicit MCP-dedicated allowlisted prefixes.
		if !allowLocalKeychain {
			return "", errors.New("scheme \"keychain\" is only permitted for local host/computer MCP servers; use a tenant-scoped vault:, secret:, or gsm:<account_id>/ reference")
		}
		for _, allowedPrefix := range []string{"mcp/servers/", "mcp/user/"} {
			if strings.HasPrefix(key, allowedPrefix) {
				rest := strings.TrimPrefix(key, allowedPrefix)
				if rest == "" {
					return "", errors.New("secret name must not be empty")
				}
				if seg, _, hasSlash := strings.Cut(rest, "/"); hasSlash && isValidULID(seg) && seg != acct {
					return "", errors.New("keychain reference must belong to the caller's tenant account")
				}
				return "keychain:" + key, nil
			}
		}
		return "", errors.New("local keychain reference must use an allowed prefix (keychain:mcp/servers/<name> or keychain:mcp/user/<name>)")

	case "env":
		return "", errors.New("scheme \"env\" is forbidden in tenant MCP configuration; use a tenant-scoped vault:, secret:, gsm:<account_id>/, or local keychain: reference")

	default:
		return "", fmt.Errorf("unsupported secret reference scheme %q", scheme)
	}
}

// toRegistrySecretRef validates raw for acct and translates tenant vault:/secret:
// references into ports.ParseSecretRef-compatible keychain:tenant/<acct>/<scheme>/<name>
// references so registry.ServerConfig.Validate and bot-side registry.Manager
// accept and resolve them without invalid_input rejections.
func toRegistrySecretRef(acct, raw string, allowLocalKeychain bool) (string, error) {
	canonical, err := validateTenantSecretRef(acct, raw, allowLocalKeychain)
	if err != nil {
		return "", err
	}
	scheme, rest, _ := strings.Cut(canonical, ":")
	switch scheme {
	case "vault", "secret":
		name := strings.TrimPrefix(rest, acct+"/")
		return "keychain:tenant/" + acct + "/" + scheme + "/" + name, nil
	case "gsm", "keychain":
		return canonical, nil
	default:
		return "", ports.ErrInvalidSecretRef
	}
}

func translateHeaderSecretRefForRegistry(acct, raw string, allowLocalKeychain bool) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("header secret reference must not be empty")
	}
	prefix := ""
	refPart := trimmed
	if sp := strings.IndexByte(trimmed, ' '); sp > 0 && sp < len(trimmed)-1 {
		prefix = trimmed[:sp] + " "
		refPart = strings.TrimSpace(trimmed[sp+1:])
	}
	translated, err := toRegistrySecretRef(acct, refPart, allowLocalKeychain)
	if err != nil {
		return "", err
	}
	return prefix + translated, nil
}

// translateServerConfigRefsForRegistry returns a clone of cfg whose Env and
// Headers secret references are strictly validated for acct and translated into
// ports.ParseSecretRef-compatible refs (keychain:/gsm:<acct>/...).
func translateServerConfigRefsForRegistry(acct string, cfg registry.ServerConfig, allowLocalKeychain bool) (registry.ServerConfig, error) {
	out := cfg.Clone()
	if len(out.Env) > 0 {
		translatedEnv := make(map[string]string, len(out.Env))
		for k, v := range out.Env {
			ref, err := toRegistrySecretRef(acct, v, allowLocalKeychain)
			if err != nil {
				return registry.ServerConfig{}, fmt.Errorf("env %q: %w", k, err)
			}
			translatedEnv[k] = ref
		}
		out.Env = translatedEnv
	}
	if len(out.Headers) > 0 {
		translatedHeaders := make(map[string]string, len(out.Headers))
		for k, v := range out.Headers {
			ref, err := translateHeaderSecretRefForRegistry(acct, v, allowLocalKeychain)
			if err != nil {
				return registry.ServerConfig{}, fmt.Errorf("header %q: %w", k, err)
			}
			translatedHeaders[k] = ref
		}
		out.Headers = translatedHeaders
	}
	return out, nil
}

func isBotHostedPlacement(runsOn registry.Placement) bool {
	return runsOn == registry.RunsOnHost || runsOn == registry.RunsOnComputer
}

// tenantScopedSecrets wraps a ports.Secrets backend so tenant MCP/OAuth
// operations can NEVER access unscoped env:, platform gsm:, or cross-tenant
// keychain: entries from the cloud process environment.
//
// When cloudMode is false (hugod / local mode), writes emit ONLY keychain:...
// candidates so KeychainStore persists secrets rather than falling back to
// volatile in-memory secretsenv on gsm: writes, while reads also permit
// validated tenant-scoped gsm:<acct>/<name> refs (delegating through
// WithSecretFallback) and resolve both singular keychain:tenant/... and plural
// keychain:tenants/... prefixes. When cloudMode is true, gsm:tenants/... is
// tried first, falling back to keychain:... and env:tenants/... on
// ports.ErrInvalidSecretRef.
type tenantScopedSecrets struct {
	inner     ports.Secrets
	cloudMode bool
}

func wrapTenantSecrets(inner ports.Secrets, cloudMode bool) ports.Secrets {
	if inner == nil {
		return nil
	}
	if ts, ok := inner.(*tenantScopedSecrets); ok {
		if ts.cloudMode == cloudMode {
			return ts
		}
		return &tenantScopedSecrets{inner: ts.inner, cloudMode: cloudMode}
	}
	return &tenantScopedSecrets{inner: inner, cloudMode: cloudMode}
}

// readOnlySecrets exposes only Get on an underlying ports.Secrets store,
// failing closed on Put so connectivity probes can never mutate secrets.
type readOnlySecrets struct {
	inner ports.Secrets
}

func (s readOnlySecrets) Get(ctx context.Context, ref string) (string, error) {
	if s.inner == nil {
		return "", errSecretsUnavailable
	}
	return s.inner.Get(ctx, ref)
}

func (s readOnlySecrets) Put(_ context.Context, _, _ string) error {
	return fmt.Errorf("%w: secret store is read-only during connectivity probes", ports.ErrInvalidInput)
}

func (s *tenantScopedSecrets) candidateRefs(ctx context.Context, ref string, forWrite bool) ([]string, bool) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, false
	}
	acct = strings.TrimSpace(acct)
	if err := validateSecretAccountID(acct); err != nil {
		return nil, false
	}
	trimmed := strings.TrimSpace(ref)

	// 1. Internal MCP OAuth token records scoped strictly to this tenant account:
	//    "keychain:mcp/oauth/<acct>/<serverID>"
	oauthPrefix := "keychain:mcp/oauth/" + acct + "/"
	if strings.HasPrefix(trimmed, oauthPrefix) {
		srvSeg := strings.TrimPrefix(trimmed, oauthPrefix)
		if err := validateSecretSegment(srvSeg); err != nil {
			return nil, false
		}
		kc := "keychain:mcp/oauth/" + acct + "/" + srvSeg
		if !s.cloudMode {
			return []string{kc}, true
		}
		return []string{
			"gsm:tenants/" + acct + "/mcp/oauth/" + srvSeg,
			kc,
			"env:tenants/" + acct + "/mcp/oauth/" + srvSeg,
		}, true
	}

	// 2. Translated tenant-isolated keychain namespace:
	//    "keychain:tenant/<acct>/(vault|secret)/<name>" or
	//    "keychain:tenants/<acct>/(vault|secret)/<name>"
	for _, entry := range []struct {
		prefix string
		plural bool
	}{
		{prefix: "keychain:tenant/" + acct + "/", plural: false},
		{prefix: "keychain:tenants/" + acct + "/", plural: true},
	} {
		if strings.HasPrefix(trimmed, entry.prefix) {
			rest := strings.TrimPrefix(trimmed, entry.prefix)
			scheme, name, ok := strings.Cut(rest, "/")
			if !ok || (scheme != "vault" && scheme != "secret") || validateSecretKeyPath(name) != nil {
				return nil, false
			}
			singularKC := "keychain:tenant/" + acct + "/" + scheme + "/" + name
			pluralKC := "keychain:tenants/" + acct + "/" + scheme + "/" + name
			if !s.cloudMode {
				if forWrite {
					return []string{singularKC}, true
				}
				if entry.plural {
					return []string{pluralKC, singularKC}, true
				}
				return []string{singularKC, pluralKC}, true
			}
			if forWrite {
				return []string{
					"gsm:tenants/" + acct + "/" + scheme + "/" + name,
					singularKC,
					"env:tenants/" + acct + "/" + scheme + "/" + name,
				}, true
			}
			if entry.plural {
				return []string{
					"gsm:tenants/" + acct + "/" + scheme + "/" + name,
					pluralKC,
					singularKC,
					"env:tenants/" + acct + "/" + scheme + "/" + name,
				}, true
			}
			return []string{
				"gsm:tenants/" + acct + "/" + scheme + "/" + name,
				singularKC,
				pluralKC,
				"env:tenants/" + acct + "/" + scheme + "/" + name,
			}, true
		}
	}

	// 3. Tenant-scoped vault:, secret:, gsm:<acct>/<name>, or (in local mode only)
	//    allowlisted local MCP user keychain prefixes (keychain:mcp/servers/...,
	//    keychain:mcp/user/...).
	if canon, err := validateTenantSecretRef(acct, trimmed, !s.cloudMode); err == nil {
		scheme, rest, _ := strings.Cut(canon, ":")
		switch scheme {
		case "vault", "secret":
			name := strings.TrimPrefix(rest, acct+"/")
			singularKC := "keychain:tenant/" + acct + "/" + scheme + "/" + name
			pluralKC := "keychain:tenants/" + acct + "/" + scheme + "/" + name
			if !s.cloudMode {
				if forWrite {
					return []string{singularKC}, true
				}
				return []string{singularKC, pluralKC}, true
			}
			if forWrite {
				return []string{
					"gsm:tenants/" + acct + "/" + scheme + "/" + name,
					singularKC,
					"env:tenants/" + acct + "/" + scheme + "/" + name,
				}, true
			}
			return []string{
				"gsm:tenants/" + acct + "/" + scheme + "/" + name,
				singularKC,
				pluralKC,
				"env:tenants/" + acct + "/" + scheme + "/" + name,
			}, true
		case "gsm":
			name := strings.TrimPrefix(rest, acct+"/")
			if !s.cloudMode {
				if forWrite {
					return nil, false
				}
				return []string{
					"gsm:tenants/" + acct + "/" + name,
					"gsm:" + acct + "/" + name,
				}, true
			}
			return []string{
				"gsm:tenants/" + acct + "/" + name,
				"gsm:" + acct + "/" + name,
				"env:tenants/" + acct + "/" + name,
			}, true
		case "keychain":
			if !s.cloudMode {
				return []string{canon}, true
			}
		}
	}
	return nil, false
}

func (s *tenantScopedSecrets) Get(ctx context.Context, ref string) (string, error) {
	if s == nil || s.inner == nil {
		return "", errSecretsUnavailable
	}
	candidates, ok := s.candidateRefs(ctx, ref, false)
	if !ok {
		return "", ports.ErrInvalidSecretRef
	}
	var lastErr error
	sawNotFound := false
	for _, cand := range candidates {
		val, err := s.inner.Get(ctx, cand)
		if err == nil {
			return val, nil
		}
		if errors.Is(err, ports.ErrNotFound) {
			sawNotFound = true
		}
		lastErr = err
		if !errors.Is(err, ports.ErrNotFound) && !errors.Is(err, ports.ErrInvalidSecretRef) {
			return "", err
		}
	}
	if sawNotFound || lastErr == nil {
		return "", ports.ErrNotFound
	}
	return "", lastErr
}

const (
	oauthStatePrefix             = "h1."
	oauthStateKeyDerivationLabel = "hugo.mcp.oauth.state.v1"
	oauthStateKeyTotalTimeout    = 2 * time.Second
	oauthStateKeyPerCallTimeout  = 500 * time.Millisecond
)

func defaultOAuthStateKey(configured []byte) []byte {
	if len(configured) >= 16 {
		cp := make([]byte, len(configured))
		copy(cp, configured)
		return cp
	}
	var key [32]byte
	_, _ = rand.Read(key[:])
	return key[:]
}

func deriveOAuthStateKeyFromMaster(master string) []byte {
	mac := hmac.New(sha256.New, []byte(master))
	_, _ = mac.Write([]byte(oauthStateKeyDerivationLabel))
	return mac.Sum(nil)
}

func isUnexpandedSecretPlaceholder(v string) bool {
	return strings.HasPrefix(v, "__GENERATE")
}

func resolveBoundedSecretValue(secrets ports.Secrets, ref string, overallDeadline time.Time) (string, bool) {
	rem := time.Until(overallDeadline)
	if rem <= 0 {
		return "", false
	}
	perCall := oauthStateKeyPerCallTimeout
	if rem < perCall {
		perCall = rem
	}
	ctx, cancel := context.WithTimeout(context.Background(), perCall)
	v, err := secrets.Get(ctx, ref)
	cancel()
	if err != nil {
		return "", false
	}
	trimmed := strings.TrimSpace(v)
	if trimmed == "" || isUnexpandedSecretPlaceholder(trimmed) {
		return "", false
	}
	if strings.HasPrefix(strings.ToLower(trimmed), string(ports.SecretSchemeGSM)+":") {
		// Dereference a gsm: pointer returned by an env: lookup (never hash a
		// raw gsm:... pointer string verbatim, and never follow chained gsm:
		// indirections).
		if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(ref)), string(ports.SecretSchemeEnv)+":") {
			return "", false
		}
		gsmRef := string(ports.SecretSchemeGSM) + ":" + strings.TrimSpace(trimmed[len(string(ports.SecretSchemeGSM))+1:])
		if gsmRef == string(ports.SecretSchemeGSM)+":" {
			return "", false
		}
		rem = time.Until(overallDeadline)
		if rem <= 0 {
			return "", false
		}
		perCall = oauthStateKeyPerCallTimeout
		if rem < perCall {
			perCall = rem
		}
		dCtx, dCancel := context.WithTimeout(context.Background(), perCall)
		resolved, dErr := secrets.Get(dCtx, gsmRef)
		dCancel()
		if dErr != nil {
			return "", false
		}
		resolved = strings.TrimSpace(resolved)
		if resolved == "" || isUnexpandedSecretPlaceholder(resolved) || strings.HasPrefix(strings.ToLower(resolved), string(ports.SecretSchemeGSM)+":") {
			return "", false
		}
		return resolved, true
	}
	return trimmed, true
}

// deriveOAuthStateSigningKey resolves the shared multi-replica OAuth state
// signing key from secrets under per-call bounded timeouts (capped overall at
// 2 seconds):
//  1. Explicit env:HUGO_MCP_OAUTH_STATE_KEY (>=16 bytes; dereferences gsm:
//     pointers and rejects __GENERATE*__ placeholders).
//  2. Deterministic HMAC-SHA256("hugo.mcp.oauth.state.v1") derived from the
//     provisioned SESSION_SIGNING_KEY (env:SESSION_SIGNING_KEY, optional mapped
//     SecretIDs["SESSION_SIGNING_KEY"], then gsm:SESSION_SIGNING_KEY) BEFORE
//     unprovisioned fallback keys so startup never burns its budget on absent
//     GSM entries first.
//  3. Optional fallbacks: env:SESSION_HMAC_SECRET, env:HUGO_SESSION_SECRET,
//     gsm:HUGO_MCP_OAUTH_STATE_KEY, gsm:SESSION_HMAC_SECRET, gsm:HUGO_SESSION_SECRET.
func deriveOAuthStateSigningKey(secrets ports.Secrets, secretIDs map[string]string) []byte {
	if secrets == nil {
		return nil
	}
	overallDeadline := time.Now().Add(oauthStateKeyTotalTimeout)

	// 1. Explicit env override first (with gsm: pointer dereferencing).
	if v, ok := resolveBoundedSecretValue(secrets, "env:HUGO_MCP_OAUTH_STATE_KEY", overallDeadline); ok && len(v) >= 16 {
		return []byte(v)
	}

	// 2. Provisioned SESSION_SIGNING_KEY (scripts/secrets/manifest.yaml) next.
	sessionSigningRefs := []string{"env:SESSION_SIGNING_KEY"}
	if mapped := strings.TrimSpace(secretIDs["SESSION_SIGNING_KEY"]); mapped != "" {
		ref := mapped
		if strings.HasPrefix(strings.ToLower(ref), string(ports.SecretSchemeGSM)+":") {
			ref = string(ports.SecretSchemeGSM) + ":" + strings.TrimSpace(ref[len(string(ports.SecretSchemeGSM))+1:])
		} else {
			ref = string(ports.SecretSchemeGSM) + ":" + ref
		}
		if ref != string(ports.SecretSchemeGSM)+":" && !strings.EqualFold(ref, "gsm:SESSION_SIGNING_KEY") {
			sessionSigningRefs = append(sessionSigningRefs, ref)
		}
	}
	sessionSigningRefs = append(sessionSigningRefs, "gsm:SESSION_SIGNING_KEY")
	for _, ref := range sessionSigningRefs {
		if v, ok := resolveBoundedSecretValue(secrets, ref, overallDeadline); ok {
			return deriveOAuthStateKeyFromMaster(v)
		}
	}

	// 3. Optional fallback env session keys, then optional fallback GSM keys.
	for _, ref := range []string{"env:SESSION_HMAC_SECRET", "env:HUGO_SESSION_SECRET"} {
		if v, ok := resolveBoundedSecretValue(secrets, ref, overallDeadline); ok {
			return deriveOAuthStateKeyFromMaster(v)
		}
	}
	if v, ok := resolveBoundedSecretValue(secrets, "gsm:HUGO_MCP_OAUTH_STATE_KEY", overallDeadline); ok && len(v) >= 16 {
		return []byte(v)
	}
	for _, ref := range []string{"gsm:SESSION_HMAC_SECRET", "gsm:HUGO_SESSION_SECRET"} {
		if v, ok := resolveBoundedSecretValue(secrets, ref, overallDeadline); ok {
			return deriveOAuthStateKeyFromMaster(v)
		}
	}
	return nil
}

func (h *Handler) sealOAuthState(acct, rawState string, expiresAt time.Time) string {
	exp := expiresAt.UTC().Unix()
	mac := computeOAuthStateMAC(h.oauthStateKey, acct, rawState, exp)
	return oauthStatePrefix +
		base64.RawURLEncoding.EncodeToString([]byte(acct)) + "." +
		base64.RawURLEncoding.EncodeToString([]byte(rawState)) + "." +
		strconv.FormatInt(exp, 10) + "." +
		base64.RawURLEncoding.EncodeToString(mac)
}

func (h *Handler) unsealOAuthState(sealed string) (acct, rawState string, ok bool) {
	if !strings.HasPrefix(sealed, oauthStatePrefix) {
		return "", "", false
	}
	body := strings.TrimPrefix(sealed, oauthStatePrefix)
	parts := strings.Split(body, ".")
	if len(parts) != 4 {
		return "", "", false
	}
	strictB64 := base64.RawURLEncoding.Strict()
	acctBytes, err := strictB64.DecodeString(parts[0])
	if err != nil {
		return "", "", false
	}
	rawBytes, err := strictB64.DecodeString(parts[1])
	if err != nil || len(rawBytes) == 0 {
		return "", "", false
	}
	expUnix, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil {
		return "", "", false
	}
	gotMAC, err := strictB64.DecodeString(parts[3])
	if err != nil || len(gotMAC) != sha256.Size {
		return "", "", false
	}
	acct = string(acctBytes)
	rawState = string(rawBytes)
	if err := validateSecretAccountID(acct); err != nil {
		return "", "", false
	}
	wantMAC := computeOAuthStateMAC(h.oauthStateKey, acct, rawState, expUnix)
	if !hmac.Equal(gotMAC, wantMAC) {
		return "", "", false
	}
	if expUnix > 0 && h.clock.Now().UTC().Unix() > expUnix {
		return "", "", false
	}
	return acct, rawState, true
}

func computeOAuthStateMAC(key []byte, acct, rawState string, expUnix int64) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte("h1|"))
	_, _ = mac.Write([]byte(acct))
	_, _ = mac.Write([]byte("|"))
	_, _ = mac.Write([]byte(rawState))
	_, _ = mac.Write([]byte("|"))
	_, _ = mac.Write([]byte(strconv.FormatInt(expUnix, 10)))
	return mac.Sum(nil)
}

func rewriteAuthURLState(rawURL, newState string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	q := u.Query()
	q.Set("state", newState)
	u.RawQuery = q.Encode()
	return u.String()
}

func isValidOAuthTokenRef(ref string) bool {
	trimmed := strings.TrimSpace(ref)
	const prefix = "keychain:mcp/oauth/"
	if !strings.HasPrefix(trimmed, prefix) {
		return false
	}
	rest := strings.TrimPrefix(trimmed, prefix)
	acctSeg, srvSeg, ok := strings.Cut(rest, "/")
	if !ok {
		return false
	}
	return validateSecretAccountID(acctSeg) == nil && validateSecretSegment(srvSeg) == nil
}

func (h *Handler) recordOAuthStateAccount(state, acct string, expiresAt time.Time) {
	if strings.TrimSpace(state) == "" || validateSecretAccountID(strings.TrimSpace(acct)) != nil {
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
	h.oauthStateAcct[state] = oauthStateEntry{accountID: strings.TrimSpace(acct), expiresAt: expiresAt}
}

func (h *Handler) peekOAuthStateAccount(state string) (string, bool) {
	if strings.TrimSpace(state) == "" {
		return "", false
	}
	h.metaMu.Lock()
	defer h.metaMu.Unlock()
	entry, ok := h.oauthStateAcct[state]
	if !ok {
		return "", false
	}
	if !entry.expiresAt.IsZero() && h.clock.Now().UTC().After(entry.expiresAt) {
		delete(h.oauthStateAcct, state)
		return "", false
	}
	return entry.accountID, true
}

func (h *Handler) deleteOAuthStateAccount(state string) {
	if strings.TrimSpace(state) == "" {
		return
	}
	h.metaMu.Lock()
	delete(h.oauthStateAcct, state)
	h.metaMu.Unlock()
}

func (s *tenantScopedSecrets) Put(ctx context.Context, ref, value string) error {
	if s == nil || s.inner == nil {
		return errSecretsUnavailable
	}
	// Strictly require a valid bound tenant account in ctx matching ref;
	// never bypass tenant isolation on OAuth callback or unbound contexts.
	candidates, ok := s.candidateRefs(ctx, ref, true)
	if !ok {
		return ports.ErrInvalidSecretRef
	}
	var lastErr error
	for _, cand := range candidates {
		err := s.inner.Put(ctx, cand, value)
		if err == nil {
			return nil
		}
		lastErr = err
		if !errors.Is(err, ports.ErrInvalidSecretRef) {
			return err
		}
	}
	if lastErr == nil {
		return ports.ErrInvalidSecretRef
	}
	return lastErr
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
				if persisted.DomainExplicit {
					loaded.domain = normalizeDomain(persisted.Domain)
					loaded.domainExplicit = loaded.domain != ""
				}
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
	explicitDomain := ""
	if meta.domainExplicit {
		explicitDomain = normalizeDomain(meta.domain)
	}
	if len(meta.envRefs) == 0 && len(meta.headerRefs) == 0 && explicitDomain == "" && meta.connectorID == "" && !meta.oauthConnected {
		return h.deleteServerMetaTx(txCtx, acct, serverID)
	}
	payload, err := json.Marshal(persistedServerMeta{
		EnvRefs:        meta.envRefs,
		HeaderRefs:     meta.headerRefs,
		Domain:         explicitDomain,
		DomainExplicit: explicitDomain != "",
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
		domainExplicit: m.domainExplicit,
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

var ssrfBlockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("2001:db8::/32"),
}

func isBlockedSSRFIP(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	ip := addr.WithZone("").Unmap()
	if ip.IsLoopback() ||
		ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() ||
		ip.IsMulticast() ||
		ip.IsUnspecified() {
		return true
	}
	for _, pfx := range ssrfBlockedPrefixes {
		if pfx.Contains(ip) {
			return true
		}
	}
	return false
}

func validatePublicHost(host string) error {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if h == "" {
		return &httpx.FieldError{Field: "/url", Message: "url must include a non-empty hostname"}
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") ||
		h == "metadata" || h == "metadata.google.internal" || strings.HasSuffix(h, ".internal") {
		return &httpx.FieldError{Field: "/url", Message: "url host is blocked by SSRF guard"}
	}
	if addr, err := netip.ParseAddr(h); err == nil {
		if isBlockedSSRFIP(addr) {
			return &httpx.FieldError{Field: "/url", Message: "url IP address is blocked by SSRF guard"}
		}
	}
	return nil
}

// validateURLNoInlineSecrets rejects remote MCP URLs missing a hostname,
// embedding userinfo or secret-bearing query/fragment parameters, or targeting
// private/loopback/link-local/unspecified/multicast/IPv4-mapped-private IPs
// unless allowPrivate is explicitly enabled for local/unit-test loopbacks.
func validateURLNoInlineSecrets(rawURL string, allowPrivate bool) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || strings.TrimSpace(u.Hostname()) == "" {
		return &httpx.FieldError{Field: "/url", Message: "url must be a valid http or https URL with a hostname"}
	}
	if u.User != nil {
		return &httpx.FieldError{Field: "/url", Message: "url must not embed credentials in userinfo"}
	}
	if !allowPrivate {
		if err := validatePublicHost(u.Hostname()); err != nil {
			return err
		}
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

// NewSSRFSafeHTTPClient returns an HTTP client for outbound MCP/connectivity
// probes that validates target hostnames and resolved netip.Addr addresses at
// dial time (both DialContext and socket Control) and refuses redirects with
// http.ErrUseLastResponse unless allowPrivate is enabled for unit tests.
func NewSSRFSafeHTTPClient(base *http.Client, allowPrivate bool) *http.Client {
	var c http.Client
	if base != nil {
		c = *base
	}
	if c.Timeout == 0 {
		c.Timeout = 10 * time.Second
	}
	var tr *http.Transport
	if baseTr, ok := c.Transport.(*http.Transport); ok && baseTr != nil {
		tr = baseTr.Clone()
	} else {
		tr = http.DefaultTransport.(*http.Transport).Clone()
	}
	tr.TLSHandshakeTimeout = 10 * time.Second
	if !allowPrivate {
		dialer := &net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
			Control: func(_ string, address string, _ syscall.RawConn) error {
				host, _, err := net.SplitHostPort(address)
				if err != nil {
					return errors.New("ssrf_blocked: invalid dial address")
				}
				addr, err := netip.ParseAddr(host)
				if err != nil || isBlockedSSRFIP(addr) {
					return errors.New("ssrf_blocked: private or non-public IP address rejected")
				}
				return nil
			},
		}
		tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, errors.New("ssrf_blocked: invalid target host:port")
			}
			if err := validatePublicHost(host); err != nil {
				return nil, err
			}
			if parsed, ipErr := netip.ParseAddr(host); ipErr == nil {
				if isBlockedSSRFIP(parsed) {
					return nil, errors.New("ssrf_blocked: private or non-public IP address rejected")
				}
				return dialer.DialContext(ctx, network, net.JoinHostPort(parsed.Unmap().String(), port))
			}
			ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil {
				return nil, fmt.Errorf("resolve host: %w", err)
			}
			if len(ips) == 0 {
				return nil, errors.New("ssrf_blocked: host resolved to no IP addresses")
			}
			for _, ip := range ips {
				if isBlockedSSRFIP(ip) {
					return nil, errors.New("ssrf_blocked: hostname resolved to private or non-public IP address")
				}
			}
			var dialErr error
			for _, ip := range ips {
				conn, cErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
				if cErr == nil {
					return conn, nil
				}
				dialErr = cErr
			}
			return nil, dialErr
		}
	}
	c.Transport = tr
	c.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &c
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

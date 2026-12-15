package enforcer

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/go-chi/chi/v5"
	"go.opentelemetry.io/otel/attribute"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// HeaderTargetAccount is the optional tenant account selector header
	// inspected by DefaultTargetAccountResolver for cross-tenant isolation.
	HeaderTargetAccount = "X-Hugo-Account"
)

// ErrUnauthenticated is returned by an Authenticator when credentials are
// missing, malformed, expired, or invalid.
var ErrUnauthenticated = errors.New("invalid credentials")

// Principal represents the authenticated caller attached to the request
// context by the authorization middleware.
type Principal struct {
	Subject     string
	UserID      string
	Email       string
	DisplayName string
	AccountID   string
	AccountSlug string
	SessionID   string
	AuthMethod  string
}

// Domain returns the caller's Casbin tenant domain (`acct:<account_id>`).
func (p Principal) Domain() string {
	return DomainForAccount(p.AccountID)
}

type principalContextKey struct{}

// WithPrincipal attaches p to ctx.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, principalContextKey{}, p)
}

// PrincipalFromContext retrieves the authenticated Principal from ctx.
func PrincipalFromContext(ctx context.Context) (Principal, bool) {
	if ctx == nil {
		return Principal{}, false
	}
	p, ok := ctx.Value(principalContextKey{}).(Principal)
	if !ok || strings.TrimSpace(p.Subject) == "" {
		return Principal{}, false
	}
	return p, true
}

// Authenticator authenticates an incoming HTTP request into a Principal.
type Authenticator interface {
	Authenticate(ctx context.Context, r *http.Request) (Principal, error)
}

// AuthenticatorFunc adapts a function to Authenticator.
type AuthenticatorFunc func(ctx context.Context, r *http.Request) (Principal, error)

// Authenticate implements Authenticator.
func (f AuthenticatorFunc) Authenticate(ctx context.Context, r *http.Request) (Principal, error) {
	return f(ctx, r)
}

// RefusalAuditEvent captures a structured authorization refusal recorded before
// returning 403 or 404. Target carries only the generic object class (e.g.
// "self", "bot") — NEVER a target tenant/resource name, secret, or email.
type RefusalAuditEvent struct {
	At        time.Time
	AccountID string
	Actor     string
	Obj       string
	Act       string
	Operation string
	Target    string
	Outcome   string
	Reason    string
	Status    int
}

// AuditRecorder persists authorization refusal audit rows.
type AuditRecorder interface {
	RecordAuthzRefusal(ctx context.Context, ev RefusalAuditEvent) error
}

// AuditChainAdapter persists RefusalAuditEvent rows into the tamper-evident
// hash-chained `audit_events` table via `*approvals.AuditChain`.
type AuditChainAdapter struct {
	chain *approvals.AuditChain
}

// NewAuditChainAdapter constructs an AuditRecorder backed by chain.
func NewAuditChainAdapter(chain *approvals.AuditChain) *AuditChainAdapter {
	return &AuditChainAdapter{chain: chain}
}

// RecordAuthzRefusal appends an authorization refusal row to `audit_events`
// scoped to ev.AccountID without any target tenant/resource name or email.
func (a *AuditChainAdapter) RecordAuthzRefusal(ctx context.Context, ev RefusalAuditEvent) error {
	if a == nil || a.chain == nil {
		return nil
	}
	acctID := strings.TrimSpace(ev.AccountID)
	if acctID == "" {
		return nil
	}
	actor := sanitizeAuditActor(ev.Actor)
	action := "authz.refused"
	if ev.Obj != "" && ev.Act != "" {
		action = "authz." + ev.Obj + "." + ev.Act
	}
	kind := string(ports.ActionKindRead)
	// Target contains ONLY the generic object class (never a tenant or object name).
	target := strings.TrimSpace(ev.Obj)
	if target == "" {
		target = "resource"
	}
	ruleID := strings.TrimSpace(ev.Reason)
	outcome := strings.TrimSpace(ev.Outcome)
	if outcome == "" {
		outcome = "deny"
	}

	acctCtx := ports.WithAccount(ctx, acctID)
	_, err := a.chain.Append(acctCtx, approvals.AuditEvent{
		AccountID: acctID,
		At:        ev.At,
		Actor:     actor,
		Action:    action,
		Kind:      &kind,
		Target:    &target,
		RuleID:    &ruleID,
		Outcome:   outcome,
	})
	return err
}

// MemoryAuditRecorder stores authorization refusal audit events in memory for
// hermetic tests and diagnostics.
type MemoryAuditRecorder struct {
	mu     sync.Mutex
	events []RefusalAuditEvent
}

// NewMemoryAuditRecorder returns an empty thread-safe MemoryAuditRecorder.
func NewMemoryAuditRecorder() *MemoryAuditRecorder {
	return &MemoryAuditRecorder{}
}

// RecordAuthzRefusal appends ev to the in-memory log.
func (m *MemoryAuditRecorder) RecordAuthzRefusal(_ context.Context, ev RefusalAuditEvent) error {
	m.mu.Lock()
	m.events = append(m.events, ev)
	m.mu.Unlock()
	return nil
}

// Events returns a snapshot copy of all recorded refusal audit events.
func (m *MemoryAuditRecorder) Events() []RefusalAuditEvent {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]RefusalAuditEvent, len(m.events))
	copy(out, m.events)
	return out
}

// OperationAuth describes the OpenAPI security and `x-authz` policy for one
// HTTP operation.
type OperationAuth struct {
	OperationID string
	Method      string
	Path        string
	Public      bool
	Obj         string
	Act         string
	Status      string
}

// OperationAuthTable indexes OpenAPI `security` and `x-authz` metadata by
// `(METHOD, pathPattern)` and supports direct Chi pattern lookup when mounted
// outside or inside generated Chi handlers. By default it reads the compiled
// operation-to-policy table generated by AUTH-XAUTHZ-LINT (`api/gen/authz.gen.go`).
type OperationAuthTable struct {
	useGenerated bool
	byKey        map[gen.OperationKey]OperationAuth
	mux          *chi.Mux
}

var noopSpecHandler = http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})

// DefaultOperationAuthTable returns an OperationAuthTable backed directly by
// the generated AUTH-XAUTHZ-LINT tables (`gen.OperationAuthzTable`,
// `gen.PublicOperationAuthzTable`, `gen.LookupRouteAuthz`, `gen.IsPublicRoute`).
func DefaultOperationAuthTable() (*OperationAuthTable, error) {
	return OperationAuthTableFromGenerated(), nil
}

// OperationAuthTableFromGenerated builds an OperationAuthTable from the
// compiled `api/gen/authz.gen.go` operation-to-policy tables.
func OperationAuthTableFromGenerated() *OperationAuthTable {
	table := &OperationAuthTable{
		useGenerated: true,
		byKey:        make(map[gen.OperationKey]OperationAuth, len(gen.OperationAuthzTable)+len(gen.PublicOperationAuthzTable)),
		mux:          chi.NewRouter(),
	}

	type routeReg struct {
		method string
		path   string
	}
	routes := make([]routeReg, 0, len(gen.OperationAuthzTable)+len(gen.PublicOperationAuthzTable))

	for _, entry := range gen.OperationAuthzTable {
		m := strings.ToUpper(strings.TrimSpace(entry.Method))
		normPath := normalizeRoutePattern(entry.Path)
		key := gen.OperationKey{Method: m, Path: normPath}
		table.byKey[key] = OperationAuth{
			OperationID: strings.TrimSpace(entry.OperationID),
			Method:      m,
			Path:        normPath,
			Public:      false,
			Obj:         strings.TrimSpace(entry.Obj),
			Act:         strings.TrimSpace(entry.Act),
		}
		routes = append(routes, routeReg{method: m, path: entry.Path})
	}
	for _, entry := range gen.PublicOperationAuthzTable {
		m := strings.ToUpper(strings.TrimSpace(entry.Method))
		normPath := normalizeRoutePattern(entry.Path)
		key := gen.OperationKey{Method: m, Path: normPath}
		table.byKey[key] = OperationAuth{
			OperationID: strings.TrimSpace(entry.OperationID),
			Method:      m,
			Path:        normPath,
			Public:      true,
		}
		routes = append(routes, routeReg{method: m, path: entry.Path})
	}

	sort.Slice(routes, func(i, j int) bool {
		if routes[i].path != routes[j].path {
			return routes[i].path < routes[j].path
		}
		return routes[i].method < routes[j].method
	})
	for _, rr := range routes {
		table.mux.Method(rr.method, rr.path, noopSpecHandler)
	}
	return table
}

// OperationAuthTableFromSpec extracts every operation's `security` and
// `x-authz` declarations from a custom `*openapi3.T` document.
func OperationAuthTableFromSpec(doc *openapi3.T) *OperationAuthTable {
	table := &OperationAuthTable{
		byKey: make(map[gen.OperationKey]OperationAuth),
		mux:   chi.NewRouter(),
	}
	if doc == nil || doc.Paths == nil {
		return table
	}
	for pathTemplate, pathItem := range doc.Paths.Map() {
		if pathItem == nil {
			continue
		}
		normPath := normalizeRoutePattern(pathTemplate)
		for method, op := range pathItem.Operations() {
			if op == nil {
				continue
			}
			m := strings.ToUpper(strings.TrimSpace(method))
			isPublic := op.Security != nil && len(*op.Security) == 0
			obj, act := extractXAuthz(op.Extensions)
			status := strings.ToLower(strings.TrimSpace(extractExtensionString(op.Extensions, "x-status")))
			if status == "" {
				status = "implemented"
			}
			key := gen.OperationKey{Method: m, Path: normPath}
			table.byKey[key] = OperationAuth{
				OperationID: strings.TrimSpace(op.OperationID),
				Method:      m,
				Path:        normPath,
				Public:      isPublic,
				Obj:         obj,
				Act:         act,
				Status:      status,
			}
			table.mux.Method(m, pathTemplate, noopSpecHandler)
		}
	}
	return table
}

// Lookup resolves the OperationAuth matching req (and extracts matched URL
// params such as `accountId` even when middleware runs before Chi route dispatch).
func (t *OperationAuthTable) Lookup(r *http.Request) (OperationAuth, map[string]string, bool) {
	if t == nil || r == nil {
		return OperationAuth{}, nil, false
	}
	method := strings.ToUpper(r.Method)

	if rctx := chi.RouteContext(r.Context()); rctx != nil {
		if pattern := normalizeRoutePattern(rctx.RoutePattern()); pattern != "" {
			if op, ok := t.lookupPattern(method, pattern); ok {
				return op, extractChiParams(rctx), true
			}
		}
	}

	reqPath := r.URL.Path
	if reqPath == "" {
		reqPath = "/"
	}
	altCtx := chi.NewRouteContext()
	if t.mux.Match(altCtx, method, reqPath) {
		pattern := normalizeRoutePattern(altCtx.RoutePattern())
		if op, ok := t.lookupPattern(method, pattern); ok {
			return op, extractChiParams(altCtx), true
		}
	}
	return OperationAuth{}, nil, false
}

func (t *OperationAuthTable) lookupPattern(method, pattern string) (OperationAuth, bool) {
	if t.useGenerated {
		if entry, ok := gen.LookupRouteAuthz(method, pattern); ok {
			return OperationAuth{
				OperationID: entry.OperationID,
				Method:      entry.Method,
				Path:        pattern,
				Public:      false,
				Obj:         entry.Obj,
				Act:         entry.Act,
			}, true
		}
		if gen.IsPublicRoute(method, pattern) {
			if op, ok := t.byKey[gen.OperationKey{Method: method, Path: pattern}]; ok {
				return op, true
			}
			return OperationAuth{Method: method, Path: pattern, Public: true}, true
		}
	}
	op, ok := t.byKey[gen.OperationKey{Method: method, Path: pattern}]
	return op, ok
}

// TargetAccountResolver optionally extracts a target tenant account identifier
// (ID or slug) addressed by req. Returning `("", false, nil)` indicates the
// request targets the caller's own active account.
type TargetAccountResolver func(ctx context.Context, r *http.Request, params map[string]string) (targetAccount string, hasTarget bool, err error)

// DefaultTargetAccountResolver inspects path param `accountId`, header
// `X-Hugo-Account`, query params `account` / `account_id`, and any pre-set
// `ports.AccountFromContext(r.Context())`.
func DefaultTargetAccountResolver(_ context.Context, r *http.Request, params map[string]string) (string, bool, error) {
	if r == nil {
		return "", false, nil
	}
	if id := strings.TrimSpace(chi.URLParam(r, "accountId")); id != "" {
		return id, true, nil
	}
	if params != nil {
		if id := strings.TrimSpace(params["accountId"]); id != "" {
			return id, true, nil
		}
	}
	if hdr := strings.TrimSpace(r.Header.Get(HeaderTargetAccount)); hdr != "" {
		return hdr, true, nil
	}
	if r.URL != nil {
		q := r.URL.Query()
		if v := strings.TrimSpace(q.Get("account_id")); v != "" {
			return v, true, nil
		}
		if v := strings.TrimSpace(q.Get("account")); v != "" {
			return v, true, nil
		}
	}
	if ctxAcct, ok := ports.AccountFromContext(r.Context()); ok && strings.TrimSpace(ctxAcct) != "" {
		return strings.TrimSpace(ctxAcct), true, nil
	}
	return "", false, nil
}

// AccountLookup resolves an account slug or ID into its canonical Account ID.
// Satisfied by `*corestore.AccountRepo` via a thin adapter or custom test double.
type AccountLookup interface {
	ResolveAccountID(ctx context.Context, idOrSlug string) (accountID string, slug string, ok bool)
}

// AccountPlanLookup optionally resolves an account's active subscription plan ID
// so the authorization middleware can fail closed on the system-protected
// `blocked` plan (`CR-049`) without breaking minimal test doubles.
type AccountPlanLookup interface {
	ResolveAccountPlanID(ctx context.Context, accountID string) (planID string, ok bool, err error)
}

// UserBlockedPlanLookup optionally reports whether an authenticated user's
// personal workspace is assigned to the system-protected `blocked` plan so
// blocking an individual user enforces `403 account_blocked` across all of
// their sessions (including shared org sessions) without mutating shared
// organization plans or locking them out of authentication (`CR-049`).
type UserBlockedPlanLookup interface {
	IsUserPersonalPlanBlocked(ctx context.Context, userID string) (bool, error)
}

// NewCoreAccountLookup adapts a `*corestore.AccountRepo` to AccountLookup.
func NewCoreAccountLookup(accounts *corestore.AccountRepo) AccountLookup {
	return coreAccountLookup{accounts: accounts}
}

type coreAccountLookup struct {
	accounts *corestore.AccountRepo
}

func (l coreAccountLookup) ResolveAccountID(ctx context.Context, idOrSlug string) (string, string, bool) {
	if l.accounts == nil {
		return "", "", false
	}
	key := strings.TrimSpace(idOrSlug)
	if key == "" {
		return "", "", false
	}
	if acct, err := l.accounts.Get(ctx, key); err == nil {
		return acct.ID, acct.Slug, true
	}
	if acct, err := l.accounts.GetBySlug(ctx, strings.ToLower(key)); err == nil {
		return acct.ID, acct.Slug, true
	}
	return "", "", false
}

func (l coreAccountLookup) ResolveAccountPlanID(ctx context.Context, accountID string) (string, bool, error) {
	if l.accounts == nil {
		return "", false, nil
	}
	key := strings.TrimSpace(accountID)
	if key == "" {
		return "", false, nil
	}
	acct, err := l.accounts.Get(ctx, key)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return "", false, nil
		}
		return "", false, err
	}
	return strings.ToLower(strings.TrimSpace(acct.PlanID)), true, nil
}

func (l coreAccountLookup) IsUserPersonalPlanBlocked(ctx context.Context, userID string) (bool, error) {
	if l.accounts == nil {
		return false, nil
	}
	return l.accounts.HasBlockedPersonalAccount(ctx, userID)
}

// MiddlewareConfig configures the OpenAPI `x-authz` HTTP authorization
// middleware.
type MiddlewareConfig struct {
	// Enforcer evaluates Casbin decisions (required).
	Enforcer *Enforcer

	// Authenticator extracts and validates caller credentials (required).
	Authenticator Authenticator

	// Spec overrides api/gen.GetSpec() when building the OperationAuthTable.
	Spec *openapi3.T

	// Table supplies a pre-built OperationAuthTable (overrides Spec if set).
	Table *OperationAuthTable

	// TargetResolver extracts any explicitly addressed tenant account from the
	// request for cross-tenant 404 enforcement. Defaults to
	// DefaultTargetAccountResolver.
	TargetResolver TargetAccountResolver

	// AccountLookup optionally resolves tenant account slugs to ULIDs when
	// comparing target accounts against the caller's active account.
	AccountLookup AccountLookup

	// Auditor records 403 and 404 authorization refusals.
	Auditor AuditRecorder

	// Logger receives `auth.auth_enforcer` structured events without secrets,
	// tokens, target names, or emails on auth refusal.
	Logger *slog.Logger

	// Clock supplies timestamps for refusal audit events.
	Clock ports.Clock
}

// Middleware enforces OpenAPI `security` and `x-authz` declarations on every
// matched API request using the shared Casbin Enforcer.
type Middleware struct {
	enforcer       *Enforcer
	authenticator  Authenticator
	table          *OperationAuthTable
	targetResolver TargetAccountResolver
	accountLookup  AccountLookup
	auditor        AuditRecorder
	logger         *slog.Logger
	clock          ports.Clock
}

// NewMiddleware validates cfg and constructs an authorization Middleware.
func NewMiddleware(cfg MiddlewareConfig) (*Middleware, error) {
	if cfg.Enforcer == nil {
		return nil, errors.New("authz/enforcer: middleware requires a non-nil Enforcer")
	}
	if cfg.Authenticator == nil {
		return nil, errors.New("authz/enforcer: middleware requires a non-nil Authenticator")
	}

	table := cfg.Table
	if table == nil {
		if cfg.Spec != nil {
			table = OperationAuthTableFromSpec(cfg.Spec)
		} else {
			var err error
			table, err = DefaultOperationAuthTable()
			if err != nil {
				return nil, err
			}
		}
	}

	targetResolver := cfg.TargetResolver
	if targetResolver == nil {
		targetResolver = DefaultTargetAccountResolver
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}

	return &Middleware{
		enforcer:       cfg.Enforcer,
		authenticator:  cfg.Authenticator,
		table:          table,
		targetResolver: targetResolver,
		accountLookup:  cfg.AccountLookup,
		auditor:        cfg.Auditor,
		logger:         logger,
		clock:          clk,
	}, nil
}

// Handler returns a `func(http.Handler) http.Handler` compatible with Chi and
// `gen.MiddlewareFunc`.
func (m *Middleware) Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		op, params, matched := m.table.Lookup(r)
		if !matched {
			next.ServeHTTP(w, r)
			return
		}

		// Public operations (`security: []`) bypass auth and Casbin enforcement (AC-3).
		if op.Public {
			next.ServeHTTP(w, r)
			return
		}

		principal, err := m.authenticator.Authenticate(r.Context(), r)
		if err != nil {
			m.logRefusal(r.Context(), "", "unauthenticated", op.Obj, op.Act)
			httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, ErrUnauthenticated)
			return
		}

		// Fail closed if a non-public operation lacks x-authz metadata.
		if op.Obj == "" || op.Act == "" {
			m.recordRefusalAudit(r.Context(), principal, op, "missing_x_authz", http.StatusForbidden)
			m.logRefusal(r.Context(), principal.AccountID, "deny_missing_x_authz", op.Obj, op.Act)
			httpx.ErrorContext(w, r.Context(), http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
			return
		}

		// Cross-tenant isolation: addressing another account's object answers
		// 404 not_found and audits the refusal without the target name (AC-6).
		if targetRaw, hasTarget, tErr := m.targetResolver(r.Context(), r, params); tErr != nil {
			m.logRefusal(r.Context(), principal.AccountID, "target_resolve_error", op.Obj, op.Act)
			httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
			return
		} else if hasTarget && !m.sameTenant(r.Context(), principal, targetRaw) {
			// Allow platform-scoped callers ONLY on platform/registry objects when
			// Casbin explicitly permits `(sub, "*", obj, act)` — no role checks in
			// code. User-scoped (`self`, `profile`) and tenant objects MUST always
			// refuse a foreign tenant target with 404 not_found + cross_tenant audit.
			platformAllowed := false
			if allowsCrossTenantPlatformAccess(op.Obj) {
				var pErr error
				platformAllowed, pErr = m.enforcer.Enforce(r.Context(), principal.Subject, PlatformDomain, op.Obj, op.Act)
				if pErr != nil {
					httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
					return
				}
			}
			if !platformAllowed {
				m.recordRefusalAudit(r.Context(), principal, op, "cross_tenant", http.StatusNotFound)
				m.logRefusal(r.Context(), principal.AccountID, "cross_tenant_not_found", op.Obj, op.Act)
				httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("resource not found"))
				return
			}
			ctx := WithPrincipal(r.Context(), principal)
			if strings.TrimSpace(principal.AccountID) != "" {
				ctx = ports.WithAccount(ctx, principal.AccountID)
			}
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}

		// Enforce `(sub, "acct:<account_id>", obj, act)` through Casbin.
		allowed, err := m.enforcer.Enforce(r.Context(), principal.Subject, principal.Domain(), op.Obj, op.Act)
		if err != nil {
			httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
			return
		}
		if !allowed && principal.Domain() != PlatformDomain &&
			(op.Obj == "platform" || (isUserScopedObject(op.Obj) && (strings.TrimSpace(principal.AccountID) == "" || strings.EqualFold(strings.TrimSpace(principal.AccountSlug), "platform")))) {
			allowed, err = m.enforcer.Enforce(r.Context(), principal.Subject, PlatformDomain, op.Obj, op.Act)
			if err != nil {
				httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
				return
			}
		}
		if !allowed {
			m.recordRefusalAudit(r.Context(), principal, op, "forbidden", http.StatusForbidden)
			httpx.ErrorContext(w, r.Context(), http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
			return
		}

		// CR-049: enforce the system-protected `blocked` plan fail-closed on
		// workspace execution, inference, interactive streams, and mutating
		// endpoints while permitting only Platform Admin recovery routes
		// (already Casbin-authorized above), profile/password self-service,
		// logout/session revocation, and safe non-upgrade metadata reads.
		// Any transient lookup error fails closed (503) rather than open.
		accountBlocked := false
		if strings.TrimSpace(principal.AccountID) != "" {
			if planLookup, ok := m.accountLookup.(AccountPlanLookup); ok {
				planID, found, planErr := planLookup.ResolveAccountPlanID(r.Context(), principal.AccountID)
				if planErr != nil {
					m.logRefusal(r.Context(), principal.AccountID, "account_plan_lookup_error", op.Obj, op.Act)
					httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("account plan verification unavailable"))
					return
				}
				if found && corestore.IsBlockedPlanID(planID) {
					accountBlocked = true
				}
			}
		}
		if !accountBlocked && strings.TrimSpace(principal.UserID) != "" {
			if userLookup, ok := m.accountLookup.(UserBlockedPlanLookup); ok {
				personalBlocked, blkErr := userLookup.IsUserPersonalPlanBlocked(r.Context(), principal.UserID)
				if blkErr != nil {
					m.logRefusal(r.Context(), principal.AccountID, "user_plan_lookup_error", op.Obj, op.Act)
					httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("account plan verification unavailable"))
					return
				}
				if personalBlocked {
					accountBlocked = true
				}
			}
		}
		if accountBlocked && !isAllowedOnBlockedAccount(op, r) {
			m.recordRefusalAudit(r.Context(), principal, op, "account_blocked", http.StatusForbidden)
			m.logRefusal(r.Context(), principal.AccountID, "account_blocked", op.Obj, op.Act)
			httpx.ErrorContext(w, r.Context(), http.StatusForbidden, httpx.CodeAccountBlocked, errors.New("account is blocked or deactivated"))
			return
		}

		ctx := WithPrincipal(r.Context(), principal)
		if strings.TrimSpace(principal.AccountID) != "" {
			ctx = ports.WithAccount(ctx, principal.AccountID)
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// RejectCrossTenant writes the canonical 404 application/problem+json response
// and audits a cross-tenant refusal without the target resource/tenant name.
// Downstream API handlers call this helper when an entity lookup finds a row
// belonging to another tenant account.
func RejectCrossTenant(
	w http.ResponseWriter,
	r *http.Request,
	principal Principal,
	obj string,
	act string,
	auditor AuditRecorder,
	enforcer *Enforcer,
	logger *slog.Logger,
) {
	ctx := context.Background()
	if r != nil {
		ctx = r.Context()
	}
	if enforcer != nil && enforcer.decisions.Name() != "" {
		enforcer.decisions.Add(ctx, 1,
			attribute.String("outcome", "deny"),
			attribute.String("obj", obj),
			attribute.String("act", act),
		)
	}
	if auditor != nil {
		auditCtx, cancel := detachedAuditContext(ctx)
		_ = auditor.RecordAuthzRefusal(auditCtx, RefusalAuditEvent{
			At:        time.Now().UTC(),
			AccountID: principal.AccountID,
			Actor:     sanitizeAuditActor(principal.Subject),
			Obj:       obj,
			Act:       act,
			Target:    obj,
			Outcome:   "deny",
			Reason:    "cross_tenant",
			Status:    http.StatusNotFound,
		})
		cancel()
	}
	if logger != nil {
		logger.LogAttrs(ctx, slog.LevelInfo, "auth.auth_enforcer",
			slog.String("account_id", principal.AccountID),
			slog.String("bot_id", ""),
			slog.String("run_id", ""),
			slog.String("outcome", "cross_tenant_not_found"),
			slog.String("obj", obj),
			slog.String("act", act),
		)
	}
	httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("resource not found"))
}

func isUserScopedObject(obj string) bool {
	return obj == "self" || obj == "profile"
}

func isWebSocketUpgrade(r *http.Request) bool {
	if r == nil {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "websocket") {
		return true
	}
	for _, v := range r.Header.Values("Connection") {
		for _, tok := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(tok), "upgrade") {
				return true
			}
		}
	}
	return false
}

func isEventStreamAccept(r *http.Request) bool {
	if r == nil {
		return false
	}
	for _, v := range r.Header.Values("Accept") {
		if strings.Contains(strings.ToLower(v), "text/event-stream") {
			return true
		}
	}
	return false
}

func isBlockedInteractiveOrStreamPath(path string) bool {
	p := normalizeRoutePattern(strings.ToLower(strings.TrimSpace(path)))
	if p == "" {
		return false
	}
	if strings.Contains(p, "/screen") || strings.Contains(p, "/terminal") || strings.Contains(p, "/stream") {
		return true
	}
	// Block exact SSE event-stream endpoints only; do NOT block normal REST reads
	// such as /api/v1/audit/events or /api/v1/calendar/events.
	if p == "/api/v1/events" || p == "/api/v1/runs/{runid}/events" {
		return true
	}
	if strings.HasPrefix(p, "/api/v1/runs/") && strings.HasSuffix(p, "/events") {
		return true
	}
	return false
}

// isAllowedOnBlockedAccount enforces a strict fail-closed allowlist for
// requests on an account or user placed on the system-protected `blocked` plan.
// Allowed:
//   - Platform Admin (`platform` / `platform_*`) operator endpoints already
//     authorized by Casbin above so an admin never bricks platform recovery.
//   - Explicit self-service account lifecycle operations: profile read/update,
//     password change, `/api/v1/me` & `/api/v1/me/permissions`, logout, and
//     personal token/session revocation.
//   - Safe read-only GET/HEAD metadata/state reads that are NOT WebSocket
//     upgrades, NOT SSE (`text/event-stream`) streams, and NOT interactive
//     screen/terminal/inference/runtime/stream endpoints.
//
// Everything else (including `self:write` workspace mutations such as
// `connectMyTeamMcpAuth`, `disconnectMyTeamMcpAuth`, `approveReauthRequest`,
// and `openComputerScreen` interactive screen takeover) fails closed with
// `403 account_blocked`.
func isAllowedOnBlockedAccount(op OperationAuth, r *http.Request) bool {
	if op.Obj == "platform" || strings.HasPrefix(op.Obj, "platform_") {
		return true
	}
	if isWebSocketUpgrade(r) || isEventStreamAccept(r) {
		return false
	}

	method := ""
	reqPath := ""
	if r != nil {
		method = strings.ToUpper(strings.TrimSpace(r.Method))
		if r.URL != nil {
			reqPath = normalizeRoutePattern(r.URL.Path)
		}
	}
	opPath := normalizeRoutePattern(op.Path)

	switch op.OperationID {
	case "getMe",
		"getMyPermissions",
		"getMyProfile",
		"updateMyProfile",
		"changeMyPassword",
		"updateMyPassword",
		"logout",
		"revokeMyToken",
		"revokeSession",
		"deleteSession":
		return true
	case "openComputerScreen",
		"openComputerTerminal",
		"openEventStream",
		"streamRunEvents":
		return false
	}

	// Path-based allowlist fallback for synthetic OpenAPI specs / unit tests
	// that omit OperationID.
	switch opPath {
	case "/api/v1/me", "/api/v1/me/permissions":
		return method == http.MethodGet || method == http.MethodHead
	case "/api/v1/me/profile":
		return method == http.MethodGet || method == http.MethodHead || method == http.MethodPatch || method == http.MethodPut
	case "/api/v1/me/password":
		return method == http.MethodPut
	case "/api/v1/auth/logout":
		return method == http.MethodPost
	case "/api/v1/me/tokens/{tokenId}", "/api/v1/auth/sessions/{sessionId}":
		return method == http.MethodDelete
	}

	// Safe read-only GET/HEAD metadata/state reads only.
	if (method != http.MethodGet && method != http.MethodHead) || !strings.EqualFold(op.Act, "read") {
		return false
	}
	if op.Obj == "inference" || op.Obj == "computer_terminal" || op.Obj == "runtime" {
		return false
	}
	if isBlockedInteractiveOrStreamPath(opPath) || isBlockedInteractiveOrStreamPath(reqPath) {
		return false
	}
	return true
}

func allowsCrossTenantPlatformAccess(obj string) bool {
	return obj == "platform" || strings.HasPrefix(obj, "platform_") || obj == "registry"
}

func (m *Middleware) sameTenant(ctx context.Context, principal Principal, targetRaw string) bool {
	target := strings.TrimSpace(targetRaw)
	if target == "" {
		return true
	}
	if strings.HasPrefix(target, AccountDomainPrefix) {
		target = strings.TrimSpace(strings.TrimPrefix(target, AccountDomainPrefix))
	}
	if principal.AccountID != "" && strings.EqualFold(target, principal.AccountID) {
		return true
	}
	if principal.AccountSlug != "" && strings.EqualFold(target, principal.AccountSlug) {
		return true
	}
	if m.accountLookup != nil {
		if resolvedID, resolvedSlug, ok := m.accountLookup.ResolveAccountID(ctx, target); ok {
			if principal.AccountID != "" && strings.EqualFold(resolvedID, principal.AccountID) {
				return true
			}
			if principal.AccountSlug != "" && resolvedSlug != "" && strings.EqualFold(resolvedSlug, principal.AccountSlug) {
				return true
			}
		}
	}
	return false
}

const refusalAuditTimeout = 5 * time.Second

func detachedAuditContext(ctx context.Context) (context.Context, context.CancelFunc) {
	base := ctx
	if base == nil {
		base = context.Background()
	}
	return context.WithTimeout(context.WithoutCancel(base), refusalAuditTimeout)
}

func (m *Middleware) recordRefusalAudit(ctx context.Context, principal Principal, op OperationAuth, reason string, status int) {
	if m.auditor == nil {
		return
	}
	ev := RefusalAuditEvent{
		At:        m.clock.Now().UTC(),
		AccountID: principal.AccountID,
		Actor:     sanitizeAuditActor(principal.Subject),
		Obj:       op.Obj,
		Act:       op.Act,
		Operation: op.OperationID,
		Target:    op.Obj, // Generic object class only — never target resource or tenant name.
		Outcome:   "deny",
		Reason:    reason,
		Status:    status,
	}
	auditCtx, cancel := detachedAuditContext(ctx)
	defer cancel()
	if err := m.auditor.RecordAuthzRefusal(auditCtx, ev); err != nil && m.logger != nil {
		m.logger.LogAttrs(auditCtx, slog.LevelWarn, "auth.auth_enforcer",
			slog.String("account_id", principal.AccountID),
			slog.String("bot_id", ""),
			slog.String("run_id", ""),
			slog.String("outcome", "audit_record_failed"),
		)
	}
}

func (m *Middleware) logRefusal(ctx context.Context, accountID, outcome, obj, act string) {
	if m.logger == nil {
		return
	}
	// NEVER log tokens, secrets, passwords, target names, or email on auth refusal.
	m.logger.LogAttrs(ctx, slog.LevelInfo, "auth.auth_enforcer",
		slog.String("account_id", accountID),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
		slog.String("obj", obj),
		slog.String("act", act),
	)
}

// --- EdDSA JWT / Dev Token Authenticator ---

// JWTAuthenticatorConfig configures JWTAuthenticator.
type JWTAuthenticatorConfig struct {
	// PublicKey verifies EdDSA session JWT signatures. When nil, ResolveSigningKey
	// is attempted using SigningKey / Env in non-production environments.
	PublicKey ed25519.PublicKey

	// SigningKey is an optional raw SESSION_SIGNING_KEY value parsed via
	// dev.ParseSigningKey when PublicKey is nil.
	SigningKey string

	// Env is the active HUGO_ENV (e.g. "local", "ci", "dev", "prod"). Tokens
	// carrying `token_use: "test_session"` are refused outside local/ci/dev.
	Env string

	// ExpectedIssuer optionally requires the JWT `iss` claim to match (trimmed
	// of trailing slashes). Empty skips strict issuer comparison.
	ExpectedIssuer string

	// Store optionally resolves JWT email / account slugs into canonical DB
	// User ULIDs and Account ULIDs (`sub = "user:<user_id>"`,
	// `account_id = "<account_id>"`).
	Store *corestore.Store

	// Clock supplies the current time for JWT expiration validation.
	Clock ports.Clock
}

// JWTAuthenticator validates EdDSA Bearer JWTs (`hugo dev token` test sessions
// in local/ci/dev and standard EdDSA session JWTs) and resolves caller
// identity against `*corestore.Store` when available.
type JWTAuthenticator struct {
	pub            ed25519.PublicKey
	env            string
	expectedIssuer string
	store          *corestore.Store
	clock          ports.Clock
}

// NewJWTAuthenticator constructs a JWTAuthenticator from cfg.
func NewJWTAuthenticator(cfg JWTAuthenticatorConfig) (*JWTAuthenticator, error) {
	env := strings.ToLower(strings.TrimSpace(cfg.Env))
	if env == "" {
		env = dev.DefaultEnv
	}

	pub := cfg.PublicKey
	if len(pub) == 0 {
		if rawKey := strings.TrimSpace(cfg.SigningKey); rawKey != "" {
			priv, err := dev.ParseSigningKey(rawKey)
			if err != nil {
				return nil, fmt.Errorf("authz/enforcer: parse session signing key: %w", err)
			}
			pub = priv.Public().(ed25519.PublicKey)
		} else if dev.IsAllowedEnv(env) {
			priv, err := dev.ResolveSigningKey("", env, nil, "")
			if err != nil {
				return nil, fmt.Errorf("authz/enforcer: resolve local signing key: %w", err)
			}
			pub = priv.Public().(ed25519.PublicKey)
		} else {
			return nil, errors.New("authz/enforcer: session signing public key is required outside local/ci/dev")
		}
	}
	if len(pub) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("authz/enforcer: invalid Ed25519 public key length %d", len(pub))
	}

	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}

	return &JWTAuthenticator{
		pub:            append(ed25519.PublicKey(nil), pub...),
		env:            env,
		expectedIssuer: strings.TrimRight(strings.TrimSpace(cfg.ExpectedIssuer), "/"),
		store:          cfg.Store,
		clock:          clk,
	}, nil
}

// Authenticate extracts and verifies the Bearer EdDSA JWT on r.
func (a *JWTAuthenticator) Authenticate(ctx context.Context, r *http.Request) (Principal, error) {
	if a == nil || r == nil {
		return Principal{}, ErrUnauthenticated
	}
	token, ok := extractBearerToken(r.Header.Get("Authorization"))
	if !ok {
		return Principal{}, ErrUnauthenticated
	}

	_, claims, err := dev.VerifyToken(token, a.pub, a.clock.Now().UTC())
	if err != nil || claims == nil {
		return Principal{}, ErrUnauthenticated
	}

	if claims.TokenUse == dev.TokenUseTestSession && !dev.IsAllowedEnv(a.env) {
		return Principal{}, ErrUnauthenticated
	}
	if a.expectedIssuer != "" {
		gotIss := strings.TrimRight(strings.TrimSpace(claims.Issuer), "/")
		if gotIss != a.expectedIssuer {
			return Principal{}, ErrUnauthenticated
		}
	}

	accountRef := strings.TrimSpace(claims.Acct)
	if accountRef == "" {
		accountRef = strings.TrimSpace(claims.Account)
	}
	sub := strings.TrimSpace(claims.Subject)
	email := strings.ToLower(strings.TrimSpace(claims.Email))
	if sub == "" && email != "" {
		sub = SubjectForUser(email)
	}
	if sub == "" || accountRef == "" {
		return Principal{}, ErrUnauthenticated
	}

	principal := Principal{
		Subject:     sub,
		UserID:      strings.TrimPrefix(sub, UserSubjectPrefix),
		Email:       email,
		AccountID:   accountRef,
		AccountSlug: accountRef,
		SessionID:   strings.TrimSpace(claims.Session),
		AuthMethod:  claims.TokenUse,
	}
	if principal.AuthMethod == "" {
		principal.AuthMethod = "session"
	}

	// Resolve canonical Account ULID and User ULID from corestore when available
	// so `hugo dev token --user owner@acme.test --account acme` maps seamlessly
	// to seeded `casbin_rule` rows (`g, user:<ulid>, role:<role>, acct:<ulid>`).
	if a.store != nil {
		if ctx != nil && ctx.Err() != nil {
			return Principal{}, ErrUnauthenticated
		}
		if acct, ok := resolveAccountFromStore(ctx, a.store, accountRef); ok {
			principal.AccountID = acct.ID
			principal.AccountSlug = acct.Slug
		} else if ctx != nil && ctx.Err() != nil {
			return Principal{}, ErrUnauthenticated
		}
		if user, ok := resolveUserFromStore(ctx, a.store, principal.UserID, email); ok {
			if st := strings.TrimSpace(user.Status); st != "" && !strings.EqualFold(st, "active") {
				return Principal{}, ErrUnauthenticated
			}
			principal.UserID = user.ID
			principal.Subject = SubjectForUser(user.ID)
			principal.Email = user.Email
			if user.DisplayName != nil {
				principal.DisplayName = strings.TrimSpace(*user.DisplayName)
			}
		} else if ctx != nil && ctx.Err() != nil {
			return Principal{}, ErrUnauthenticated
		}
	}

	return principal, nil
}

func resolveAccountFromStore(ctx context.Context, store *corestore.Store, ref string) (corestore.Account, bool) {
	if store == nil || strings.TrimSpace(ref) == "" {
		return corestore.Account{}, false
	}
	accounts := store.Accounts()
	if acct, err := accounts.Get(ctx, ref); err == nil {
		return acct, true
	}
	if acct, err := accounts.GetBySlug(ctx, strings.ToLower(ref)); err == nil {
		return acct, true
	}
	return corestore.Account{}, false
}

func resolveUserFromStore(ctx context.Context, store *corestore.Store, userID, email string) (corestore.User, bool) {
	if store == nil {
		return corestore.User{}, false
	}
	users := store.Users()
	trimmedID := strings.TrimSpace(userID)
	trimmedEmail := strings.ToLower(strings.TrimSpace(email))
	if trimmedID != "" {
		if u, err := users.Get(ctx, trimmedID); err == nil {
			return u, true
		}
	}
	// Fall back to email lookup only when the token subject itself carried the
	// email (as minted by `hugo dev token`) or omitted a user ID — never let an
	// unknown ULID subject cross-match another user by email.
	if trimmedEmail != "" && (trimmedID == "" || strings.EqualFold(trimmedID, trimmedEmail)) {
		if u, err := users.GetByEmail(ctx, trimmedEmail); err == nil {
			return u, true
		}
	}
	return corestore.User{}, false
}

func extractBearerToken(authHeader string) (string, bool) {
	parts := strings.Fields(strings.TrimSpace(authHeader))
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || parts[1] == "" {
		return "", false
	}
	return parts[1], true
}

// sanitizeAuditActor ensures refusal audit rows never persist a raw caller
// email address (rules: never log email on auth refusal).
func sanitizeAuditActor(actor string) string {
	trimmed := strings.TrimSpace(actor)
	if trimmed == "" || strings.Contains(trimmed, "@") {
		return "user:redacted"
	}
	return trimmed
}

func extractChiParams(rctx *chi.Context) map[string]string {
	if rctx == nil || len(rctx.URLParams.Keys) == 0 {
		return nil
	}
	out := make(map[string]string, len(rctx.URLParams.Keys))
	for i, k := range rctx.URLParams.Keys {
		if i < len(rctx.URLParams.Values) {
			out[k] = rctx.URLParams.Values[i]
		}
	}
	return out
}

func normalizeRoutePattern(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	for strings.Contains(p, "//") {
		p = strings.ReplaceAll(p, "//", "/")
	}
	if len(p) > 1 && strings.HasSuffix(p, "/") {
		p = strings.TrimRight(p, "/")
	}
	return p
}

func extractXAuthz(ext map[string]any) (string, string) {
	if ext == nil {
		return "", ""
	}
	raw, ok := ext["x-authz"]
	if !ok || raw == nil {
		return "", ""
	}
	switch v := raw.(type) {
	case map[string]any:
		return strings.TrimSpace(asString(v["obj"])), strings.TrimSpace(asString(v["act"]))
	case json.RawMessage:
		var parsed struct {
			Obj string `json:"obj"`
			Act string `json:"act"`
		}
		if err := json.Unmarshal(v, &parsed); err == nil {
			return strings.TrimSpace(parsed.Obj), strings.TrimSpace(parsed.Act)
		}
	}
	return "", ""
}

func extractExtensionString(ext map[string]any, key string) string {
	if ext == nil {
		return ""
	}
	raw, ok := ext[key]
	if !ok || raw == nil {
		return ""
	}
	switch v := raw.(type) {
	case string:
		return v
	case json.RawMessage:
		var s string
		if err := json.Unmarshal(v, &s); err == nil {
			return s
		}
		return strings.Trim(string(v), `"`)
	default:
		return fmt.Sprint(v)
	}
}

func asString(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

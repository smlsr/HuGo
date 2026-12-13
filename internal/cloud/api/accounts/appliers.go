package accounts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/httpx"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Cloud-to-bot command types emitted by accounts writes and handled by hugod's
// command inbox appliers.
const (
	CmdAccountUpdated    = "account.updated"
	CmdMemberInvited     = "member.invited"
	CmdMemberRoleUpdated = "member.role_updated"
	CmdMemberRemoved     = "member.removed"
)

// AccountUpdatedCommand is the command-log payload for CmdAccountUpdated.
type AccountUpdatedCommand struct {
	IdempotencyKey string    `json:"idempotency_key,omitempty"`
	AccountID      string    `json:"account_id"`
	Name           string    `json:"name"`
	Slug           string    `json:"slug"`
	PlanID         string    `json:"plan_id"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// MemberInvitedCommand is the command-log payload for CmdMemberInvited.
type MemberInvitedCommand struct {
	IdempotencyKey string    `json:"idempotency_key,omitempty"`
	AccountID      string    `json:"account_id"`
	UserID         string    `json:"user_id"`
	MembershipID   string    `json:"membership_id"`
	GrantID        string    `json:"grant_id"`
	Email          string    `json:"email"`
	DisplayName    string    `json:"display_name,omitempty"`
	AuthType       string    `json:"auth_type"`
	Status         string    `json:"status"`
	Role           string    `json:"role"`
	GrantedBy      string    `json:"granted_by"`
	CreatedAt      time.Time `json:"created_at"`
}

// MemberRoleUpdatedCommand is the command-log payload for CmdMemberRoleUpdated.
type MemberRoleUpdatedCommand struct {
	IdempotencyKey string    `json:"idempotency_key,omitempty"`
	AccountID      string    `json:"account_id"`
	UserID         string    `json:"user_id"`
	GrantID        string    `json:"grant_id"`
	Role           string    `json:"role"`
	GrantedBy      string    `json:"granted_by"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// MemberRemovedCommand is the command-log payload for CmdMemberRemoved.
type MemberRemovedCommand struct {
	IdempotencyKey string    `json:"idempotency_key,omitempty"`
	AccountID      string    `json:"account_id"`
	UserID         string    `json:"user_id"`
	MembershipID   string    `json:"membership_id"`
	RemovedAt      time.Time `json:"removed_at"`
}

type commandAck struct {
	AccountID    string `json:"account_id"`
	UserID       string `json:"user_id,omitempty"`
	MembershipID string `json:"membership_id,omitempty"`
	Role         string `json:"role,omitempty"`
	Removed      bool   `json:"removed,omitempty"`
	Idempotent   bool   `json:"idempotent,omitempty"`
}

// RegisterAppliers registers the four account and member CommandAppliers on
// appliers so hugod's command inbox converges its local SQLite store on
// cloud-originated account and membership changes.
func RegisterAppliers(appliers ports.Appliers, h *Handler) error {
	if appliers == nil {
		return fmt.Errorf("%w: appliers registry must not be nil", ports.ErrInvalidInput)
	}
	if h == nil {
		return fmt.Errorf("%w: accounts handler must not be nil", ports.ErrInvalidInput)
	}

	entries := []struct {
		cmdType string
		fn      ports.CommandApplier
	}{
		{CmdAccountUpdated, h.applyAccountUpdated},
		{CmdMemberInvited, h.applyMemberInvited},
		{CmdMemberRoleUpdated, h.applyMemberRoleUpdated},
		{CmdMemberRemoved, h.applyMemberRemoved},
	}
	for _, entry := range entries {
		if err := appliers.Register(entry.cmdType, entry.fn); err != nil {
			return fmt.Errorf("accounts: register applier %q: %w", entry.cmdType, err)
		}
	}
	return nil
}

type tunnelTransportContextKey struct{}

// WithVerifiedTunnelTransport marks ctx as arriving over an authenticated
// cloud-to-hugod tunnel transport. Untrusted requests lacking this marker are
// rejected fail-closed if they supply forwarded X-Hugo-* identity/account
// headers.
func WithVerifiedTunnelTransport(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, tunnelTransportContextKey{}, true)
}

// IsVerifiedTunnelTransport reports whether ctx originated from a verified
// tunnel transport.
func IsVerifiedTunnelTransport(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(tunnelTransportContextKey{}).(bool)
	return v
}

var forwardedIdentityHeaders = []string{
	authzenforcer.HeaderTargetAccount,
	"X-Hugo-Actor",
	"X-Hugo-Scopes",
	"X-Hugo-User",
	"X-Hugo-User-Id",
	"X-Hugo-Subject",
	"X-Hugo-Principal",
	"X-Hugo-Role",
	"X-Hugo-Roles",
	"X-Hugo-Tenant",
	"X-Hugo-Identity",
}

func hasForwardedIdentityHeaders(r *http.Request) bool {
	if r == nil {
		return false
	}
	for _, hdr := range forwardedIdentityHeaders {
		if strings.TrimSpace(r.Header.Get(hdr)) != "" {
			return true
		}
	}
	return false
}

// NewLocalHandler builds a Handler configured for hugod's local SQLite store
// (without cloud-to-bot command re-enqueuing) so hugod can serve the same 6
// OpenAPI account and member operations locally. It fails closed unless
// cfg.Enforcer implements LocalAuthorizer (Enforce) so MountLocal always
// enforces Casbin x-authz policy.
func NewLocalHandler(cfg Config) (*Handler, error) {
	if cfg.Enforcer == nil {
		return nil, fmt.Errorf("%w: local handler requires a Casbin enforcer", ports.ErrInvalidInput)
	}
	if _, ok := cfg.Enforcer.(LocalAuthorizer); !ok {
		return nil, fmt.Errorf("%w: local handler enforcer must implement Enforce", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(cfg.ServiceName) == "" {
		cfg.ServiceName = "hugod"
	}
	cfg.Commands = nil
	cfg.Devices = nil
	h, err := NewHandler(cfg)
	if err != nil {
		return nil, err
	}
	h.localMode = true
	return h, nil
}

// MountLocal mounts the 6 accounts OpenAPI routes on r using h and optional
// caller authentication middleware (for example hugod's local socket or
// verified Ed25519 tunnel identity middleware). MountLocal attaches caller
// middlewares followed by localAuthzMiddleware directly on the Chi router
// BEFORE ServerInterfaceWrapper performs parameter binding (in standard
// outer-to-inner Chi order): untrusted X-Hugo-* forwarded identity headers
// without a verified tunnel transport are rejected with 401, missing
// authenticated Principals are rejected with 401, cross-tenant targets answer
// 404, and Casbin denials answer 403.
func MountLocal(r chi.Router, h *Handler, middlewares ...gen.MiddlewareFunc) {
	if r == nil || h == nil {
		return
	}
	srv := WrapServer(gen.Unimplemented{}, h)
	wrapper := gen.ServerInterfaceWrapper{
		Handler: srv,
		ErrorHandlerFunc: func(w http.ResponseWriter, req *http.Request, err error) {
			httpx.ErrorContext(w, req.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		},
	}

	chain := make([]func(http.Handler) http.Handler, 0, len(middlewares)+1)
	for _, mw := range middlewares {
		if mw != nil {
			chain = append(chain, mw)
		}
	}
	chain = append(chain, localAuthzMiddleware(h))

	scoped := r.With(chain...)
	scoped.Get("/api/v1/accounts/{accountId}", wrapper.GetAccount)
	scoped.Patch("/api/v1/accounts/{accountId}", wrapper.UpdateAccount)
	scoped.Get("/api/v1/accounts/{accountId}/members", wrapper.ListMembers)
	scoped.Post("/api/v1/accounts/{accountId}/members", wrapper.InviteMember)
	scoped.Patch("/api/v1/accounts/{accountId}/members/{userId}", wrapper.UpdateMemberRole)
	scoped.Delete("/api/v1/accounts/{accountId}/members/{userId}", wrapper.RemoveMember)
}

func localAuthzMiddleware(h *Handler) gen.MiddlewareFunc {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if hasForwardedIdentityHeaders(r) && !IsVerifiedTunnelTransport(r.Context()) {
				h.logOutcome(r.Context(), slog.LevelWarn, "", "localAuthz", "untrusted_tunnel_headers")
				httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("untrusted forwarded headers"))
				return
			}

			routePattern := ""
			if rctx := chi.RouteContext(r.Context()); rctx != nil {
				routePattern = rctx.RoutePattern()
			}
			authzEntry, ok := gen.LookupRouteAuthz(r.Method, routePattern)
			if !ok || authzEntry.Obj == "" || authzEntry.Act == "" {
				h.logOutcome(r.Context(), slog.LevelWarn, "", "localAuthz", "missing_x_authz")
				httpx.ErrorContext(w, r.Context(), http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
				return
			}

			principal, ok := authzenforcer.PrincipalFromContext(r.Context())
			if !ok || strings.TrimSpace(principal.Subject) == "" || strings.TrimSpace(principal.AccountID) == "" {
				h.logOutcome(r.Context(), slog.LevelWarn, "", authzEntry.OperationID, "unauthenticated")
				httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, authzenforcer.ErrUnauthenticated)
				return
			}

			if h.localAuthz == nil {
				h.logOutcome(r.Context(), slog.LevelWarn, principal.AccountID, authzEntry.OperationID, "missing_enforcer")
				httpx.ErrorContext(w, r.Context(), http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
				return
			}

			if ctxAcct, hasAcct := ports.AccountFromContext(r.Context()); hasAcct && ctxAcct != "" && ctxAcct != principal.AccountID {
				h.logOutcome(r.Context(), slog.LevelWarn, principal.AccountID, authzEntry.OperationID, "cross_tenant_not_found")
				_ = h.recordAudit(r.Context(), principal.AccountID, "authz.cross_tenant", authzEntry.Obj, "not_found")
				httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("resource not found"))
				return
			}

			if hdrAcct := strings.TrimSpace(r.Header.Get(authzenforcer.HeaderTargetAccount)); hdrAcct != "" {
				if !h.targetMatchesPrincipalAccount(r.Context(), principal, hdrAcct) {
					h.logOutcome(r.Context(), slog.LevelWarn, principal.AccountID, authzEntry.OperationID, "cross_tenant_not_found")
					_ = h.recordAudit(r.Context(), principal.AccountID, "authz.cross_tenant", authzEntry.Obj, "not_found")
					httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("resource not found"))
					return
				}
			}

			if pathAcct := strings.TrimSpace(chi.URLParam(r, "accountId")); pathAcct != "" {
				if !h.targetMatchesPrincipalAccount(r.Context(), principal, pathAcct) {
					h.logOutcome(r.Context(), slog.LevelWarn, principal.AccountID, authzEntry.OperationID, "cross_tenant_not_found")
					_ = h.recordAudit(r.Context(), principal.AccountID, "authz.cross_tenant", authzEntry.Obj, "not_found")
					httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("resource not found"))
					return
				}
			}

			allowed, err := h.localAuthz.Enforce(r.Context(), principal.Subject, principal.Domain(), authzEntry.Obj, authzEntry.Act)
			if err != nil {
				h.logOutcome(r.Context(), slog.LevelError, principal.AccountID, authzEntry.OperationID, "enforcer_error")
				httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
				return
			}
			if !allowed {
				h.logOutcome(r.Context(), slog.LevelWarn, principal.AccountID, authzEntry.OperationID, "forbidden")
				_ = h.recordAudit(r.Context(), principal.AccountID, "authz.deny", authzEntry.Obj, "forbidden")
				httpx.ErrorContext(w, r.Context(), http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
				return
			}

			ctx := ports.WithAccount(r.Context(), principal.AccountID)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func (h *Handler) targetMatchesPrincipalAccount(ctx context.Context, principal authzenforcer.Principal, rawTarget string) bool {
	target := strings.TrimSpace(rawTarget)
	if target == "" {
		return false
	}
	if target == principal.AccountID {
		return true
	}
	if principal.AccountSlug != "" && strings.EqualFold(target, principal.AccountSlug) {
		return true
	}
	if acct, err := h.accounts.Get(ctx, target); err == nil {
		return acct.ID == principal.AccountID
	}
	if acct, err := h.findAccountBySlug(ctx, target); err == nil {
		return acct.ID == principal.AccountID
	}
	return false
}

func prepareCommandContext(ctx context.Context, cmd ports.Command) (context.Context, string, ports.CommandResult, bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	acct := strings.TrimSpace(cmd.AccountID)
	if ctxAcct, ok := ports.AccountFromContext(ctx); ok && ctxAcct != "" {
		if acct != "" && acct != ctxAcct {
			return ctx, "", rejectCmd("tenant_mismatch"), false
		}
		acct = ctxAcct
	}
	if acct == "" {
		return ctx, "", rejectCmd("missing_account"), false
	}
	return ports.WithAccount(ctx, acct), acct, ports.CommandResult{}, true
}

func (h *Handler) applyAccountUpdated(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctx, acct, reject, ok := prepareCommandContext(ctx, cmd)
	if !ok {
		return reject, nil
	}
	ctx, span := h.tracer.Start(ctx, "accounts.apply_command",
		trace.WithAttributes(attribute.String("hugo.command_type", CmdAccountUpdated)))
	defer span.End()

	var payload AccountUpdatedCommand
	if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
		return rejectCmd("invalid_payload"), nil
	}
	if payload.AccountID == "" || payload.AccountID != acct {
		return rejectCmd("tenant_mismatch"), nil
	}
	if strings.TrimSpace(payload.Name) == "" || strings.TrimSpace(payload.Slug) == "" {
		return rejectCmd("invalid_payload"), nil
	}

	err := h.withAccountMutationLock(ctx, acct, func() error {
		return h.tx.InTx(ctx, func(txCtx context.Context) error {
			tenantTxCtx := ports.WithAccount(txCtx, acct)
			if lockErr := h.lockAccountInTx(tenantTxCtx, acct); lockErr != nil {
				return lockErr
			}
			planID := strings.TrimSpace(payload.PlanID)
			createdAt := payload.UpdatedAt.UTC()
			if existing, getErr := h.accounts.Get(tenantTxCtx, acct); getErr == nil {
				if planID == "" {
					planID = existing.PlanID
				}
				if !existing.CreatedAt.IsZero() {
					createdAt = existing.CreatedAt
				}
			} else if !errors.Is(getErr, ports.ErrNotFound) {
				return getErr
			}
			if planID == "" {
				planID = "free"
			}
			if createdAt.IsZero() {
				createdAt = h.clock.Now().UTC()
			}
			return h.accounts.Put(tenantTxCtx, corestore.Account{
				ID:        acct,
				Name:      strings.TrimSpace(payload.Name),
				Slug:      strings.TrimSpace(payload.Slug),
				PlanID:    planID,
				CreatedAt: createdAt,
			})
		})
	})
	if err != nil {
		return classifyApplierError(err)
	}
	return okCmd(commandAck{AccountID: acct}), nil
}

func (h *Handler) applyMemberInvited(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctx, acct, reject, ok := prepareCommandContext(ctx, cmd)
	if !ok {
		return reject, nil
	}
	ctx, span := h.tracer.Start(ctx, "accounts.apply_command",
		trace.WithAttributes(attribute.String("hugo.command_type", CmdMemberInvited)))
	defer span.End()

	var payload MemberInvitedCommand
	if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
		return rejectCmd("invalid_payload"), nil
	}
	if payload.AccountID == "" || payload.AccountID != acct {
		return rejectCmd("tenant_mismatch"), nil
	}
	if strings.TrimSpace(payload.UserID) == "" || strings.TrimSpace(payload.Email) == "" {
		return rejectCmd("invalid_payload"), nil
	}
	role, err := validateAccountRole(payload.Role)
	if err != nil {
		return rejectCmd("invalid_role"), nil
	}

	now := payload.CreatedAt.UTC()
	if now.IsZero() {
		now = h.clock.Now().UTC()
	}
	membershipID := strings.TrimSpace(payload.MembershipID)
	if membershipID == "" {
		membershipID = corestore.NewULID()
	}
	grantID := strings.TrimSpace(payload.GrantID)
	if grantID == "" {
		grantID = corestore.NewULID()
	}
	authType := strings.TrimSpace(payload.AuthType)
	if authType == "" {
		authType = string(gen.AccountAuthTypeOidc)
	}
	status := strings.TrimSpace(payload.Status)
	if status == "" {
		status = string(gen.AccountStatusInvited)
	}
	grantedBy := strings.TrimSpace(payload.GrantedBy)
	if grantedBy == "" {
		grantedBy = "sync:cloud"
	}

	var (
		idempotent bool
		oldRoles   []string
		ackRole    = string(role)
	)
	err = h.withAccountMutationLock(ctx, acct, func() error {
		return h.tx.InTx(ctx, func(txCtx context.Context) error {
			tenantTxCtx := ports.WithAccount(txCtx, acct)
			if lockErr := h.lockAccountInTx(tenantTxCtx, acct); lockErr != nil {
				return lockErr
			}
			var dn *string
			if trimmedDN := strings.TrimSpace(payload.DisplayName); trimmedDN != "" {
				dn = &trimmedDN
			}
			if _, getErr := h.users.Get(tenantTxCtx, payload.UserID); errors.Is(getErr, ports.ErrNotFound) {
				if putErr := h.users.Put(tenantTxCtx, corestore.User{
					ID:          payload.UserID,
					Email:       strings.ToLower(strings.TrimSpace(payload.Email)),
					DisplayName: dn,
					AuthType:    authType,
					Status:      status,
					CreatedAt:   now,
				}); putErr != nil {
					return putErr
				}
			} else if getErr != nil {
				return getErr
			}

			existingMemberships, mErr := h.memberships.List(tenantTxCtx, ports.ListOpts{
				Limit:  1,
				Filter: map[string]string{"user_id": payload.UserID},
			})
			if mErr != nil {
				return mErr
			}
			if len(existingMemberships.Items) > 0 {
				// Replayed invite for an existing member is an idempotent NO-OP:
				// preserve the member's current grant ID and role so a replay
				// can never revert subsequent role promotions/demotions or a sole owner.
				membershipID = existingMemberships.Items[0].ID
				idempotent = true
				existingGrants, gErr := h.listUserGrants(tenantTxCtx, payload.UserID)
				if gErr != nil {
					return gErr
				}
				currentRoles := extractAccountRoles(filterAccountGrants(existingGrants, acct), acct)
				if len(currentRoles) > 0 {
					ackRole = currentRoles[0]
				}
				return nil
			}

			if putErr := h.memberships.Put(tenantTxCtx, corestore.Membership{
				ID:        membershipID,
				AccountID: acct,
				UserID:    payload.UserID,
				CreatedAt: now,
			}); putErr != nil {
				return putErr
			}

			existingGrants, gErr := h.listUserGrants(tenantTxCtx, payload.UserID)
			if gErr != nil {
				return gErr
			}
			accountGrants := filterAccountGrants(existingGrants, acct)
			oldRoles = extractAccountRoles(accountGrants, acct)
			for _, g := range accountGrants {
				if g.ID == grantID {
					continue
				}
				if delErr := h.grants.Delete(tenantTxCtx, g.ID); delErr != nil && !errors.Is(delErr, ports.ErrNotFound) {
					return delErr
				}
			}

			if putErr := h.grants.Put(tenantTxCtx, corestore.Grant{
				ID:        grantID,
				AccountID: acct,
				UserID:    payload.UserID,
				Role:      string(role),
				ScopeType: scopeTypeAccount,
				ScopeID:   acct,
				GrantedBy: grantedBy,
				CreatedAt: now,
			}); putErr != nil {
				return putErr
			}
			return h.syncCasbinRuleInTx(tenantTxCtx, payload.UserID, acct, []string{string(role)})
		})
	})
	if err != nil {
		return classifyApplierError(err)
	}
	if !idempotent {
		_ = h.syncEnforcerAfterCommit(ctx, payload.UserID, acct, oldRoles, []string{string(role)})
	}
	return okCmd(commandAck{
		AccountID:    acct,
		UserID:       payload.UserID,
		MembershipID: membershipID,
		Role:         ackRole,
		Idempotent:   idempotent,
	}), nil
}

func (h *Handler) applyMemberRoleUpdated(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctx, acct, reject, ok := prepareCommandContext(ctx, cmd)
	if !ok {
		return reject, nil
	}
	ctx, span := h.tracer.Start(ctx, "accounts.apply_command",
		trace.WithAttributes(attribute.String("hugo.command_type", CmdMemberRoleUpdated)))
	defer span.End()

	var payload MemberRoleUpdatedCommand
	if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
		return rejectCmd("invalid_payload"), nil
	}
	if payload.AccountID == "" || payload.AccountID != acct {
		return rejectCmd("tenant_mismatch"), nil
	}
	if strings.TrimSpace(payload.UserID) == "" {
		return rejectCmd("invalid_payload"), nil
	}
	role, err := validateAccountRole(payload.Role)
	if err != nil {
		return rejectCmd("invalid_role"), nil
	}

	now := payload.UpdatedAt.UTC()
	if now.IsZero() {
		now = h.clock.Now().UTC()
	}
	grantID := strings.TrimSpace(payload.GrantID)
	if grantID == "" {
		grantID = corestore.NewULID()
	}
	grantedBy := strings.TrimSpace(payload.GrantedBy)
	if grantedBy == "" {
		grantedBy = "sync:cloud"
	}

	var oldRoles []string
	err = h.withAccountMutationLock(ctx, acct, func() error {
		return h.tx.InTx(ctx, func(txCtx context.Context) error {
			tenantTxCtx := ports.WithAccount(txCtx, acct)
			if lockErr := h.lockAccountInTx(tenantTxCtx, acct); lockErr != nil {
				return lockErr
			}
			if _, mErr := h.findMembership(tenantTxCtx, payload.UserID); mErr != nil {
				return mErr
			}
			existingGrants, gErr := h.listUserGrants(tenantTxCtx, payload.UserID)
			if gErr != nil {
				return gErr
			}
			accountGrants := filterAccountGrants(existingGrants, acct)
			oldRoles = extractAccountRoles(accountGrants, acct)
			for _, g := range accountGrants {
				if delErr := h.grants.Delete(tenantTxCtx, g.ID); delErr != nil && !errors.Is(delErr, ports.ErrNotFound) {
					return delErr
				}
			}
			if putErr := h.grants.Put(tenantTxCtx, corestore.Grant{
				ID:        grantID,
				AccountID: acct,
				UserID:    payload.UserID,
				Role:      string(role),
				ScopeType: scopeTypeAccount,
				ScopeID:   acct,
				GrantedBy: grantedBy,
				CreatedAt: now,
			}); putErr != nil {
				return putErr
			}
			return h.syncCasbinRuleInTx(tenantTxCtx, payload.UserID, acct, []string{string(role)})
		})
	})
	if err != nil {
		return classifyApplierError(err)
	}
	_ = h.syncEnforcerAfterCommit(ctx, payload.UserID, acct, oldRoles, []string{string(role)})
	return okCmd(commandAck{
		AccountID: acct,
		UserID:    payload.UserID,
		Role:      string(role),
	}), nil
}

func (h *Handler) applyMemberRemoved(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctx, acct, reject, ok := prepareCommandContext(ctx, cmd)
	if !ok {
		return reject, nil
	}
	ctx, span := h.tracer.Start(ctx, "accounts.apply_command",
		trace.WithAttributes(attribute.String("hugo.command_type", CmdMemberRemoved)))
	defer span.End()

	var payload MemberRemovedCommand
	if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
		return rejectCmd("invalid_payload"), nil
	}
	if payload.AccountID == "" || payload.AccountID != acct {
		return rejectCmd("tenant_mismatch"), nil
	}
	if strings.TrimSpace(payload.UserID) == "" {
		return rejectCmd("invalid_payload"), nil
	}

	var (
		oldRoles   []string
		idempotent bool
	)
	err := h.withAccountMutationLock(ctx, acct, func() error {
		return h.tx.InTx(ctx, func(txCtx context.Context) error {
			tenantTxCtx := ports.WithAccount(txCtx, acct)
			if lockErr := h.lockAccountInTx(tenantTxCtx, acct); lockErr != nil {
				return lockErr
			}
			membership, mErr := h.findMembership(tenantTxCtx, payload.UserID)
			if errors.Is(mErr, ports.ErrNotFound) {
				idempotent = true
				return h.syncCasbinRuleInTx(tenantTxCtx, payload.UserID, acct, nil)
			}
			if mErr != nil {
				return mErr
			}
			existingGrants, gErr := h.listUserGrants(tenantTxCtx, payload.UserID)
			if gErr != nil {
				return gErr
			}
			accountGrants := filterAccountGrants(existingGrants, acct)
			oldRoles = extractAccountRoles(accountGrants, acct)
			for _, g := range accountGrants {
				if delErr := h.grants.Delete(tenantTxCtx, g.ID); delErr != nil && !errors.Is(delErr, ports.ErrNotFound) {
					return delErr
				}
			}
			if delErr := h.memberships.Delete(tenantTxCtx, membership.ID); delErr != nil && !errors.Is(delErr, ports.ErrNotFound) {
				return delErr
			}
			return h.syncCasbinRuleInTx(tenantTxCtx, payload.UserID, acct, nil)
		})
	})
	if err != nil {
		return classifyApplierError(err)
	}
	_ = h.syncEnforcerAfterCommit(ctx, payload.UserID, acct, oldRoles, nil)
	return okCmd(commandAck{
		AccountID:  acct,
		UserID:     payload.UserID,
		Removed:    true,
		Idempotent: idempotent,
	}), nil
}

func okCmd(ack commandAck) ports.CommandResult {
	raw, _ := json.Marshal(ack)
	return ports.CommandResult{Data: raw}
}

func rejectCmd(reason string) ports.CommandResult {
	return ports.CommandResult{
		Rejected: true,
		Reason:   reason,
	}
}

func classifyApplierError(err error) (ports.CommandResult, error) {
	switch {
	case errors.Is(err, ports.ErrNotFound):
		return rejectCmd("not_found"), nil
	case errors.Is(err, ports.ErrInvalidInput):
		return rejectCmd("invalid_payload"), nil
	case errors.Is(err, ports.ErrConflict):
		return rejectCmd("conflict"), nil
	default:
		return ports.CommandResult{}, err
	}
}

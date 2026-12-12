package accounts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/api/gen"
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

// NewLocalHandler builds a Handler configured for hugod's local SQLite store
// (without cloud-to-bot command re-enqueuing) so hugod can serve the same 6
// OpenAPI account and member operations locally.
func NewLocalHandler(cfg Config) (*Handler, error) {
	if strings.TrimSpace(cfg.ServiceName) == "" {
		cfg.ServiceName = "hugod"
	}
	cfg.Commands = nil
	cfg.Devices = nil
	return NewHandler(cfg)
}

// MountLocal mounts the 6 accounts OpenAPI routes on r using h and optional
// middleware (for example hugod's local socket/tunnel identity middleware).
func MountLocal(r chi.Router, h *Handler, middlewares ...gen.MiddlewareFunc) {
	if r == nil || h == nil {
		return
	}
	srv := WrapServer(gen.Unimplemented{}, h)
	wrapper := gen.ServerInterfaceWrapper{
		Handler:            srv,
		HandlerMiddlewares: middlewares,
		ErrorHandlerFunc: func(w http.ResponseWriter, req *http.Request, err error) {
			httpx.ErrorContext(w, req.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		},
	}
	r.Get("/api/v1/accounts/{accountId}", wrapper.GetAccount)
	r.Patch("/api/v1/accounts/{accountId}", wrapper.UpdateAccount)
	r.Get("/api/v1/accounts/{accountId}/members", wrapper.ListMembers)
	r.Post("/api/v1/accounts/{accountId}/members", wrapper.InviteMember)
	r.Patch("/api/v1/accounts/{accountId}/members/{userId}", wrapper.UpdateMemberRole)
	r.Delete("/api/v1/accounts/{accountId}/members/{userId}", wrapper.RemoveMember)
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

	err := h.tx.InTx(ctx, func(txCtx context.Context) error {
		planID := strings.TrimSpace(payload.PlanID)
		createdAt := payload.UpdatedAt.UTC()
		if existing, getErr := h.accounts.Get(txCtx, acct); getErr == nil {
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
		return h.accounts.Put(txCtx, corestore.Account{
			ID:        acct,
			Name:      strings.TrimSpace(payload.Name),
			Slug:      strings.TrimSpace(payload.Slug),
			PlanID:    planID,
			CreatedAt: createdAt,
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
		authType = string(gen.Oidc)
	}
	status := strings.TrimSpace(payload.Status)
	if status == "" {
		status = string(gen.Invited)
	}
	grantedBy := strings.TrimSpace(payload.GrantedBy)
	if grantedBy == "" {
		grantedBy = "sync:cloud"
	}

	var idempotent bool
	err = h.tx.InTx(ctx, func(txCtx context.Context) error {
		tenantTxCtx := ports.WithAccount(txCtx, acct)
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
			membershipID = existingMemberships.Items[0].ID
			idempotent = true
		} else if putErr := h.memberships.Put(tenantTxCtx, corestore.Membership{
			ID:        membershipID,
			AccountID: acct,
			UserID:    payload.UserID,
			CreatedAt: now,
		}); putErr != nil {
			return putErr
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
	if err != nil {
		return classifyApplierError(err)
	}
	_ = h.syncEnforcerAfterCommit(ctx, payload.UserID, acct, nil, []string{string(role)})
	return okCmd(commandAck{
		AccountID:    acct,
		UserID:       payload.UserID,
		MembershipID: membershipID,
		Role:         string(role),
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
	err = h.tx.InTx(ctx, func(txCtx context.Context) error {
		tenantTxCtx := ports.WithAccount(txCtx, acct)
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
	err := h.tx.InTx(ctx, func(txCtx context.Context) error {
		tenantTxCtx := ports.WithAccount(txCtx, acct)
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

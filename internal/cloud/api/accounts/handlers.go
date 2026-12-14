// Package accounts implements HUGO's Cloud API and local handlers plus
// bot-side command appliers for the 6 account & member operations defined in
// api/openapi/paths/accounts.yaml (ticket API-ACCOUNTS):
//
//   - getAccount        GET    /api/v1/accounts/{accountId}
//   - updateAccount     PATCH  /api/v1/accounts/{accountId}
//   - listMembers       GET    /api/v1/accounts/{accountId}/members
//   - inviteMember      POST   /api/v1/accounts/{accountId}/members
//   - updateMemberRole  PATCH  /api/v1/accounts/{accountId}/members/{userId}
//   - removeMember      DELETE /api/v1/accounts/{accountId}/members/{userId}
//
// Reads come directly from the cloud repositories scoped by account so they
// work while bot devices are offline. Writes update the authoritative cloud
// store and Casbin grouping rows transactionally, enqueue ordered commands via
// ports.Commands for paired devices, and emit structured api.api_accounts logs
// without leaking secrets, tokens, or emails on auth refusal.
package accounts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"net/http"
	"net/mail"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/casbin/casbin/v2"
	"github.com/jackc/pgx/v5/pgconn"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	logEventName = "api.api_accounts"
	tracerName   = "hugo/internal/cloud/api/accounts"

	maxAccountNameLen = 128
	minAccountSlugLen = 2
	maxAccountSlugLen = 64
	maxDisplayNameLen = 128
	maxEmailLen       = 254

	scopeTypeAccount = "acct"
	rolePrefix       = "role:"

	postCommitSyncTimeout = 5 * time.Second
)

var (
	accountSlugRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,62}[a-z0-9])?$`)

	canonicalAccountRoles = map[string]gen.AccountRole{
		string(gen.AccountRoleOwner):    gen.AccountRoleOwner,
		string(gen.AccountRoleAdmin):    gen.AccountRoleAdmin,
		string(gen.AccountRoleMember):   gen.AccountRoleMember,
		string(gen.AccountRoleViewer):   gen.AccountRoleViewer,
		string(gen.AccountRoleApprover): gen.AccountRoleApprover,
	}

	roleOrder = map[string]int{
		string(gen.AccountRoleOwner):    1,
		string(gen.AccountRoleAdmin):    2,
		string(gen.AccountRoleMember):   3,
		string(gen.AccountRoleViewer):   4,
		string(gen.AccountRoleApprover): 5,
	}

	validAuthTypes = map[string]gen.AccountAuthType{
		string(gen.AccountAuthTypeLocal): gen.AccountAuthTypeLocal,
		string(gen.AccountAuthTypeOidc):  gen.AccountAuthTypeOidc,
		string(gen.AccountAuthTypeScim):  gen.AccountAuthTypeScim,
	}

	validUserStatuses = map[string]gen.AccountStatus{
		string(gen.AccountStatusActive):   gen.AccountStatusActive,
		string(gen.AccountStatusInvited):  gen.AccountStatusInvited,
		string(gen.AccountStatusDisabled): gen.AccountStatusDisabled,
	}
)

// CasbinRuleStore persists Casbin `g` rows inside the active store transaction
// (satisfied by *corestore.CasbinRuleRepo).
type CasbinRuleStore interface {
	List(ctx context.Context) ([]corestore.CasbinRule, error)
	Add(ctx context.Context, rule corestore.CasbinRule) (corestore.CasbinRule, error)
	Delete(ctx context.Context, id int64) error
}

// PolicySyncer reloads and broadcasts Casbin policy updates after a grant
// mutation commits (satisfied by *authzenforcer.Enforcer).
type PolicySyncer interface {
	AddGroupingPolicy(ctx context.Context, sub, role, dom string) (bool, error)
	RemoveGroupingPolicy(ctx context.Context, sub, role, dom string) (bool, error)
	ReloadPolicy(ctx context.Context) error
	NotifyChange(ctx context.Context) error
}

// LocalAuthorizer evaluates Casbin (sub, dom, obj, act) authorization checks
// for local hugod HTTP routes (satisfied by *authzenforcer.Enforcer).
type LocalAuthorizer interface {
	Enforce(ctx context.Context, sub, dom, obj, act string) (bool, error)
}

type syncedEnforcerProvider interface {
	Synced() *casbin.SyncedEnforcer
}

// AccountLocker acquires an exclusive per-account mutation lock before a
// transactional read-check-write sequence begins.
type AccountLocker interface {
	LockAccount(ctx context.Context, accountID string) (unlock func(), err error)
}

// DeviceLister enumerates paired device IDs belonging to an account so write
// operations can enqueue ordered commands via ports.Commands.
type DeviceLister interface {
	ListAccountDeviceIDs(ctx context.Context, accountID string) ([]string, error)
}

// DeviceListerFunc adapts a function to DeviceLister.
type DeviceListerFunc func(ctx context.Context, accountID string) ([]string, error)

// ListAccountDeviceIDs implements DeviceLister.
func (f DeviceListerFunc) ListAccountDeviceIDs(ctx context.Context, accountID string) ([]string, error) {
	return f(ctx, accountID)
}

// AuditEvent captures one account or membership mutation audit record.
type AuditEvent struct {
	At        time.Time
	AccountID string
	Actor     string
	Action    string
	Target    string
	Outcome   string
}

// AuditRecorder persists account mutation audit events (without secrets or emails).
type AuditRecorder interface {
	RecordAccountAudit(ctx context.Context, ev AuditEvent) error
}

type auditChainAdapter struct {
	chain *approvals.AuditChain
}

func (a *auditChainAdapter) RecordAccountAudit(ctx context.Context, ev AuditEvent) error {
	if a == nil || a.chain == nil {
		return nil
	}
	acct := strings.TrimSpace(ev.AccountID)
	if acct == "" {
		return nil
	}
	actor := sanitizeAuditActor(ev.Actor)
	kind := "account_setting"
	target := ev.Target
	_, err := a.chain.Append(ports.WithAccount(ctx, acct), approvals.AuditEvent{
		AccountID: acct,
		Actor:     actor,
		Action:    ev.Action,
		Kind:      &kind,
		Target:    &target,
		Outcome:   ev.Outcome,
		At:        ev.At,
	})
	if isMissingTableError(err) {
		return nil
	}
	return err
}

// Config configures an accounts Handler.
type Config struct {
	Tx              ports.Tx
	CoreStore       *corestore.Store
	Accounts        ports.AccountRepo[corestore.Account]
	Users           ports.UserRepo[corestore.User]
	Memberships     ports.MembershipRepo[corestore.Membership]
	Grants          ports.GrantRepo[corestore.Grant]
	CasbinRules     CasbinRuleStore
	Enforcer        PolicySyncer
	Commands        ports.Commands
	Forwarder       ports.Forwarder
	Devices         DeviceLister
	AccountLocker   AccountLocker
	IdempotencyRepo ports.Repo[httpx.IdempotencyRecord]
	Auditor         AuditRecorder
	Clock           ports.Clock
	Logger          *slog.Logger
	Tracer          trace.Tracer
	ServiceName     string
}

// Handler implements the 6 OpenAPI account and member operations using the
// generated gen.StrictServerInterface request and response types.
type Handler struct {
	tx              ports.Tx
	coreStore       *corestore.Store
	accounts        ports.AccountRepo[corestore.Account]
	users           ports.UserRepo[corestore.User]
	memberships     ports.MembershipRepo[corestore.Membership]
	grants          ports.GrantRepo[corestore.Grant]
	casbinRules     CasbinRuleStore
	enforcer        PolicySyncer
	localAuthz      LocalAuthorizer
	localMode       bool
	commands        ports.Commands
	forwarder       ports.Forwarder
	devices         DeviceLister
	accountLocker   AccountLocker
	lockScope       any
	idempotencyRepo ports.Repo[httpx.IdempotencyRecord]
	auditor         AuditRecorder
	clock           ports.Clock
	logger          *slog.Logger
	tracer          trace.Tracer
	serviceName     string
}

// NewHandler validates cfg and returns a configured accounts Handler.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.Accounts == nil {
		return nil, fmt.Errorf("%w: accounts repository must not be nil", ports.ErrInvalidInput)
	}
	if cfg.Users == nil {
		return nil, fmt.Errorf("%w: users repository must not be nil", ports.ErrInvalidInput)
	}
	if cfg.Memberships == nil {
		return nil, fmt.Errorf("%w: memberships repository must not be nil", ports.ErrInvalidInput)
	}
	if cfg.Grants == nil {
		return nil, fmt.Errorf("%w: grants repository must not be nil", ports.ErrInvalidInput)
	}

	tx := cfg.Tx
	if tx == nil {
		tx = noopTx{}
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	tracer := cfg.Tracer
	if tracer == nil {
		tracer = otel.Tracer(tracerName)
	}
	serviceName := strings.TrimSpace(cfg.ServiceName)
	if serviceName == "" {
		serviceName = "hugo-cloud-api"
	}

	var localAuthz LocalAuthorizer
	if la, ok := cfg.Enforcer.(LocalAuthorizer); ok {
		localAuthz = la
	}

	coreSt := cfg.CoreStore
	if coreSt == nil {
		if store, ok := tx.(*corestore.Store); ok && store != nil {
			coreSt = store
		}
	}

	h := &Handler{
		tx:              tx,
		coreStore:       coreSt,
		accounts:        cfg.Accounts,
		users:           cfg.Users,
		memberships:     cfg.Memberships,
		grants:          cfg.Grants,
		casbinRules:     cfg.CasbinRules,
		enforcer:        cfg.Enforcer,
		localAuthz:      localAuthz,
		commands:        cfg.Commands,
		forwarder:       cfg.Forwarder,
		devices:         cfg.Devices,
		accountLocker:   cfg.AccountLocker,
		idempotencyRepo: cfg.IdempotencyRepo,
		auditor:         cfg.Auditor,
		clock:           clk,
		logger:          logger,
		tracer:          tracer,
		serviceName:     serviceName,
	}
	h.lockScope = lockScopeID(tx, h)
	if store, ok := tx.(*corestore.Store); ok && store != nil && store.Dialect() == corestore.DialectPostgres {
		if err := ensurePostgresAdvisoryLockCallback(store.DB()); err != nil {
			return nil, fmt.Errorf("accounts: register postgres advisory lock callback: %w", err)
		}
	}
	return h, nil
}

type noopTx struct{}

func (noopTx) InTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return fn(ctx)
}

// GetAccount handles GET /api/v1/accounts/{accountId}.
func (h *Handler) GetAccount(ctx context.Context, request gen.GetAccountRequestObject) (gen.GetAccountResponseObject, error) {
	ctx, span := h.tracer.Start(ctx, "accounts.get_account",
		trace.WithAttributes(attribute.String("hugo.operation", "getAccount")))
	defer span.End()

	acct, err := h.resolveTargetAccount(ctx, request.AccountId)
	if err != nil {
		h.logOutcome(ctx, logLevelForError(err), callerAccountID(ctx), "getAccount", outcomeForError(err))
		return nil, err
	}

	kind := corestore.AccountKindPersonal
	if h.coreStore != nil {
		if k, kErr := h.coreStore.GetAccountKind(ctx, acct.ID); kErr == nil {
			kind = k
		}
	}

	h.logOutcome(ctx, slog.LevelInfo, acct.ID, "getAccount", "ok")
	ver := buildinfo.FullVersion()
	return gen.GetAccount200JSONResponse{
		Body: accountToGenWithKind(acct, kind),
		Headers: gen.GetAccount200ResponseHeaders{
			XHugoVersion: &ver,
		},
	}, nil
}

// UpdateAccount handles PATCH /api/v1/accounts/{accountId}.
func (h *Handler) UpdateAccount(ctx context.Context, request gen.UpdateAccountRequestObject) (gen.UpdateAccountResponseObject, error) {
	ctx, span := h.tracer.Start(ctx, "accounts.update_account",
		trace.WithAttributes(attribute.String("hugo.operation", "updateAccount")))
	defer span.End()

	targetAcct, err := h.resolveTargetAccount(ctx, request.AccountId)
	if err != nil {
		h.logOutcome(ctx, logLevelForError(err), callerAccountID(ctx), "updateAccount", outcomeForError(err))
		return nil, err
	}

	namePatch, slugPatch, err := parseUpdateAccountBody(request.Body)
	if err != nil {
		h.logOutcome(ctx, slog.LevelInfo, targetAcct.ID, "updateAccount", "validation_failed")
		return nil, err
	}

	var updated corestore.Account
	err = h.withAccountMutationLock(ctx, targetAcct.ID, func() error {
		deviceIDs, devErr := h.listTargetDevices(ctx, targetAcct.ID)
		if devErr != nil {
			return devErr
		}
		return h.tx.InTx(ports.WithAccount(ctx, targetAcct.ID), func(txCtx context.Context) error {
			tenantTxCtx := ports.WithAccount(txCtx, targetAcct.ID)
			if lockErr := h.lockAccountInTx(tenantTxCtx, targetAcct.ID); lockErr != nil {
				return lockErr
			}
			cur, getErr := h.accounts.Get(tenantTxCtx, targetAcct.ID)
			if getErr != nil {
				return getErr
			}
			if namePatch != nil {
				cur.Name = *namePatch
			}
			if slugPatch != nil && *slugPatch != cur.Slug {
				existing, slugErr := h.findAccountBySlug(txCtx, *slugPatch)
				if slugErr == nil && existing.ID != cur.ID {
					return httpx.Problem{
						Status: http.StatusConflict,
						Code:   httpx.CodeConflict,
						Detail: "account slug is already in use",
					}
				}
				if slugErr != nil && !errors.Is(slugErr, ports.ErrNotFound) {
					return slugErr
				}
				cur.Slug = *slugPatch
			}
			if putErr := h.accounts.Put(txCtx, cur); putErr != nil {
				return putErr
			}
			updated = cur

			cmdPayload := AccountUpdatedCommand{
				AccountID: cur.ID,
				Name:      cur.Name,
				Slug:      cur.Slug,
				PlanID:    cur.PlanID,
				UpdatedAt: h.clock.Now().UTC(),
			}
			if request.Params.IdempotencyKey != nil {
				cmdPayload.IdempotencyKey = strings.TrimSpace(*request.Params.IdempotencyKey)
			}
			return h.enqueueAccountCommandToDevices(txCtx, cur.ID, deviceIDs, CmdAccountUpdated, cmdPayload)
		})
	})
	if err != nil {
		h.logOutcome(ctx, logLevelForError(err), targetAcct.ID, "updateAccount", outcomeForError(err))
		return nil, err
	}
	if auditErr := h.recordAudit(ctx, updated.ID, "account.updated", "account", "ok"); auditErr != nil {
		h.logOutcome(ctx, slog.LevelWarn, updated.ID, "updateAccount", "audit_error")
	}

	kind := corestore.AccountKindPersonal
	if h.coreStore != nil {
		if k, kErr := h.coreStore.GetAccountKind(ctx, updated.ID); kErr == nil {
			kind = k
		}
	}

	h.logOutcome(ctx, slog.LevelInfo, updated.ID, "updateAccount", "ok")
	ver := buildinfo.FullVersion()
	return gen.UpdateAccount200JSONResponse{
		Body: accountToGenWithKind(updated, kind),
		Headers: gen.UpdateAccount200ResponseHeaders{
			XHugoVersion: &ver,
		},
	}, nil
}

// ListMembers handles GET /api/v1/accounts/{accountId}/members.
func (h *Handler) ListMembers(ctx context.Context, request gen.ListMembersRequestObject) (gen.ListMembersResponseObject, error) {
	ctx, span := h.tracer.Start(ctx, "accounts.list_members",
		trace.WithAttributes(attribute.String("hugo.operation", "listMembers")))
	defer span.End()

	targetAcct, err := h.resolveTargetAccount(ctx, request.AccountId)
	if err != nil {
		h.logOutcome(ctx, logLevelForError(err), callerAccountID(ctx), "listMembers", outcomeForError(err))
		return nil, err
	}

	cursor := ""
	if request.Params.Cursor != nil && strings.TrimSpace(*request.Params.Cursor) != "" {
		cursor = strings.TrimSpace(*request.Params.Cursor)
		if err := httpx.ValidateCursor(cursor); err != nil {
			h.logOutcome(ctx, slog.LevelInfo, targetAcct.ID, "listMembers", "invalid_cursor")
			return nil, err
		}
	}

	limit := httpx.DefaultLimit
	if request.Params.Limit != nil {
		if *request.Params.Limit < 1 {
			h.logOutcome(ctx, slog.LevelInfo, targetAcct.ID, "listMembers", "invalid_limit")
			return nil, httpx.ErrInvalidLimit
		}
		limit = httpx.NormalizeLimit(*request.Params.Limit)
	}

	tenantCtx := ports.WithAccount(ctx, targetAcct.ID)
	page, err := h.memberships.List(tenantCtx, ports.ListOpts{
		Cursor: cursor,
		Limit:  limit,
	})
	if err != nil {
		h.logOutcome(ctx, logLevelForError(err), targetAcct.ID, "listMembers", outcomeForError(err))
		return nil, err
	}

	items := make([]gen.Account, 0, len(page.Items))
	for _, membership := range page.Items {
		user, userErr := h.users.Get(tenantCtx, membership.UserID)
		if errIsNotFound(userErr) {
			continue
		}
		if userErr != nil {
			h.logOutcome(ctx, slog.LevelError, targetAcct.ID, "listMembers", "user_lookup_error")
			return nil, userErr
		}
		userGrants, gErr := h.listUserGrants(tenantCtx, membership.UserID)
		if gErr != nil {
			h.logOutcome(ctx, slog.LevelError, targetAcct.ID, "listMembers", "grants_lookup_error")
			return nil, gErr
		}
		items = append(items, memberToGen(user, membership, extractAccountRoles(userGrants, targetAcct.ID)))
	}

	h.logOutcome(ctx, slog.LevelInfo, targetAcct.ID, "listMembers", "ok")
	ver := buildinfo.FullVersion()
	resp := gen.ListMembers200JSONResponse{
		Headers: gen.ListMembers200ResponseHeaders{
			XHugoVersion: &ver,
		},
	}
	resp.Body.Items = items
	if page.NextCursor != "" {
		nc := page.NextCursor
		resp.Body.NextCursor = &nc
	}
	return resp, nil
}

// InviteMember handles POST /api/v1/accounts/{accountId}/members.
func (h *Handler) InviteMember(ctx context.Context, request gen.InviteMemberRequestObject) (gen.InviteMemberResponseObject, error) {
	ctx, span := h.tracer.Start(ctx, "accounts.invite_member",
		trace.WithAttributes(attribute.String("hugo.operation", "inviteMember")))
	defer span.End()

	targetAcct, err := h.resolveTargetAccount(ctx, request.AccountId)
	if err != nil {
		h.logOutcome(ctx, logLevelForError(err), callerAccountID(ctx), "inviteMember", outcomeForError(err))
		return nil, err
	}

	parsed, err := parseInviteMemberBody(request.Body)
	if err != nil {
		h.logOutcome(ctx, slog.LevelInfo, targetAcct.ID, "inviteMember", "validation_failed")
		return nil, err
	}

	now := h.clock.Now().UTC()
	var (
		memberUser corestore.User
		membership corestore.Membership
	)

	err = h.withAccountMutationLock(ctx, targetAcct.ID, func() error {
		deviceIDs, devErr := h.listTargetDevices(ctx, targetAcct.ID)
		if devErr != nil {
			return devErr
		}
		return h.tx.InTx(ports.WithAccount(ctx, targetAcct.ID), func(txCtx context.Context) error {
			tenantTxCtx := ports.WithAccount(txCtx, targetAcct.ID)
			if lockErr := h.lockAccountInTx(tenantTxCtx, targetAcct.ID); lockErr != nil {
				return lockErr
			}

			existingUser, userErr := h.findUserByEmail(tenantTxCtx, parsed.email)
			switch {
			case userErr == nil:
				memberUser = existingUser
				existingMemberships, mErr := h.memberships.List(tenantTxCtx, ports.ListOpts{
					Limit:  1,
					Filter: map[string]string{"user_id": memberUser.ID},
				})
				if mErr != nil {
					return mErr
				}
				if len(existingMemberships.Items) > 0 {
					return httpx.Problem{
						Status: http.StatusConflict,
						Code:   httpx.CodeConflict,
						Detail: "user is already a member of this account",
					}
				}
			case errors.Is(userErr, ports.ErrNotFound):
				var displayName *string
				if parsed.displayName != "" {
					dn := parsed.displayName
					displayName = &dn
				}
				memberUser = corestore.User{
					ID:          corestore.NewULID(),
					Email:       parsed.email,
					DisplayName: displayName,
					AuthType:    string(parsed.authType),
					Status:      string(gen.AccountStatusInvited),
					CreatedAt:   now,
				}
				if putErr := h.users.Put(tenantTxCtx, memberUser); putErr != nil {
					return putErr
				}
			default:
				return userErr
			}

			membership = corestore.Membership{
				ID:        corestore.NewULID(),
				AccountID: targetAcct.ID,
				UserID:    memberUser.ID,
				CreatedAt: now,
			}
			if putErr := h.memberships.Put(tenantTxCtx, membership); putErr != nil {
				return putErr
			}

			grant := corestore.Grant{
				ID:        corestore.NewULID(),
				AccountID: targetAcct.ID,
				UserID:    memberUser.ID,
				Role:      string(parsed.role),
				ScopeType: scopeTypeAccount,
				ScopeID:   targetAcct.ID,
				GrantedBy: actorGrantSource(ctx),
				CreatedAt: now,
			}
			if putErr := h.grants.Put(tenantTxCtx, grant); putErr != nil {
				return putErr
			}

			if syncErr := h.syncCasbinRuleInTx(tenantTxCtx, memberUser.ID, targetAcct.ID, []string{string(parsed.role)}); syncErr != nil {
				return syncErr
			}

			displayNameVal := ""
			if memberUser.DisplayName != nil {
				displayNameVal = *memberUser.DisplayName
			}
			cmdPayload := MemberInvitedCommand{
				AccountID:    targetAcct.ID,
				UserID:       memberUser.ID,
				MembershipID: membership.ID,
				GrantID:      grant.ID,
				Email:        memberUser.Email,
				DisplayName:  displayNameVal,
				AuthType:     memberUser.AuthType,
				Status:       memberUser.Status,
				Role:         grant.Role,
				GrantedBy:    grant.GrantedBy,
				CreatedAt:    now,
			}
			if request.Params.IdempotencyKey != nil {
				cmdPayload.IdempotencyKey = strings.TrimSpace(*request.Params.IdempotencyKey)
			}
			return h.enqueueAccountCommandToDevices(tenantTxCtx, targetAcct.ID, deviceIDs, CmdMemberInvited, cmdPayload)
		})
	})
	if err != nil {
		h.logOutcome(ctx, logLevelForError(err), targetAcct.ID, "inviteMember", outcomeForError(err))
		return nil, err
	}
	if auditErr := h.recordAudit(ctx, targetAcct.ID, "member.invited", "member", "ok"); auditErr != nil {
		h.logOutcome(ctx, slog.LevelWarn, targetAcct.ID, "inviteMember", "audit_error")
	}

	if syncErr := h.syncEnforcerAfterCommit(ctx, memberUser.ID, targetAcct.ID, nil, []string{string(parsed.role)}); syncErr != nil {
		h.logOutcome(ctx, slog.LevelWarn, targetAcct.ID, "inviteMember", "enforcer_sync_error")
	}

	h.logOutcome(ctx, slog.LevelInfo, targetAcct.ID, "inviteMember", "ok")
	ver := buildinfo.FullVersion()
	return gen.InviteMember200JSONResponse{
		Body: memberToGen(memberUser, membership, []string{string(parsed.role)}),
		Headers: gen.InviteMember200ResponseHeaders{
			XHugoVersion: &ver,
		},
	}, nil
}

// UpdateMemberRole handles PATCH /api/v1/accounts/{accountId}/members/{userId}.
func (h *Handler) UpdateMemberRole(ctx context.Context, request gen.UpdateMemberRoleRequestObject) (gen.UpdateMemberRoleResponseObject, error) {
	ctx, span := h.tracer.Start(ctx, "accounts.update_member_role",
		trace.WithAttributes(attribute.String("hugo.operation", "updateMemberRole")))
	defer span.End()

	targetAcct, err := h.resolveTargetAccount(ctx, request.AccountId)
	if err != nil {
		h.logOutcome(ctx, logLevelForError(err), callerAccountID(ctx), "updateMemberRole", outcomeForError(err))
		return nil, err
	}

	userID := strings.TrimSpace(request.UserId)
	if userID == "" {
		h.logOutcome(ctx, slog.LevelInfo, targetAcct.ID, "updateMemberRole", "not_found")
		return nil, ports.ErrNotFound
	}

	newRole, err := parseUpdateMemberRoleBody(request.Body)
	if err != nil {
		h.logOutcome(ctx, slog.LevelInfo, targetAcct.ID, "updateMemberRole", "validation_failed")
		return nil, err
	}

	now := h.clock.Now().UTC()
	var (
		memberUser corestore.User
		membership corestore.Membership
		oldRoles   []string
	)

	err = h.withAccountMutationLock(ctx, targetAcct.ID, func() error {
		deviceIDs, devErr := h.listTargetDevices(ctx, targetAcct.ID)
		if devErr != nil {
			return devErr
		}
		return h.tx.InTx(ports.WithAccount(ctx, targetAcct.ID), func(txCtx context.Context) error {
			tenantTxCtx := ports.WithAccount(txCtx, targetAcct.ID)
			if lockErr := h.lockAccountInTx(tenantTxCtx, targetAcct.ID); lockErr != nil {
				return lockErr
			}

			foundMembership, mErr := h.findMembership(tenantTxCtx, userID)
			if mErr != nil {
				return mErr
			}
			membership = foundMembership

			user, uErr := h.users.Get(tenantTxCtx, userID)
			if uErr != nil {
				return uErr
			}
			memberUser = user

			existingGrants, gErr := h.listUserGrants(tenantTxCtx, userID)
			if gErr != nil {
				return gErr
			}
			accountGrants := filterAccountGrants(existingGrants, targetAcct.ID)
			oldRoles = extractAccountRoles(accountGrants, targetAcct.ID)

			if hasRole(oldRoles, string(gen.AccountRoleOwner)) && newRole != gen.AccountRoleOwner {
				hasOtherOwner, oErr := h.hasAnotherAccountOwner(tenantTxCtx, targetAcct.ID, userID)
				if oErr != nil {
					return oErr
				}
				if !hasOtherOwner {
					return httpx.Problem{
						Status: http.StatusConflict,
						Code:   httpx.CodeConflict,
						Detail: "cannot demote the last owner of an account",
					}
				}
			}

			for _, g := range accountGrants {
				if delErr := h.grants.Delete(tenantTxCtx, g.ID); delErr != nil && !errors.Is(delErr, ports.ErrNotFound) {
					return delErr
				}
			}

			newGrant := corestore.Grant{
				ID:        corestore.NewULID(),
				AccountID: targetAcct.ID,
				UserID:    userID,
				Role:      string(newRole),
				ScopeType: scopeTypeAccount,
				ScopeID:   targetAcct.ID,
				GrantedBy: actorGrantSource(ctx),
				CreatedAt: now,
			}
			if putErr := h.grants.Put(tenantTxCtx, newGrant); putErr != nil {
				return putErr
			}

			if syncErr := h.syncCasbinRuleInTx(tenantTxCtx, userID, targetAcct.ID, []string{string(newRole)}); syncErr != nil {
				return syncErr
			}

			cmdPayload := MemberRoleUpdatedCommand{
				AccountID: targetAcct.ID,
				UserID:    userID,
				GrantID:   newGrant.ID,
				Role:      newGrant.Role,
				GrantedBy: newGrant.GrantedBy,
				UpdatedAt: now,
			}
			if request.Params.IdempotencyKey != nil {
				cmdPayload.IdempotencyKey = strings.TrimSpace(*request.Params.IdempotencyKey)
			}
			return h.enqueueAccountCommandToDevices(tenantTxCtx, targetAcct.ID, deviceIDs, CmdMemberRoleUpdated, cmdPayload)
		})
	})
	if err != nil {
		h.logOutcome(ctx, logLevelForError(err), targetAcct.ID, "updateMemberRole", outcomeForError(err))
		return nil, err
	}
	if auditErr := h.recordAudit(ctx, targetAcct.ID, "member.role_updated", "member", "ok"); auditErr != nil {
		h.logOutcome(ctx, slog.LevelWarn, targetAcct.ID, "updateMemberRole", "audit_error")
	}

	if syncErr := h.syncEnforcerAfterCommit(ctx, userID, targetAcct.ID, oldRoles, []string{string(newRole)}); syncErr != nil {
		h.logOutcome(ctx, slog.LevelWarn, targetAcct.ID, "updateMemberRole", "enforcer_sync_error")
	}

	h.logOutcome(ctx, slog.LevelInfo, targetAcct.ID, "updateMemberRole", "ok")
	ver := buildinfo.FullVersion()
	return gen.UpdateMemberRole200JSONResponse{
		Body: memberToGen(memberUser, membership, []string{string(newRole)}),
		Headers: gen.UpdateMemberRole200ResponseHeaders{
			XHugoVersion: &ver,
		},
	}, nil
}

// RemoveMember handles DELETE /api/v1/accounts/{accountId}/members/{userId}.
func (h *Handler) RemoveMember(ctx context.Context, request gen.RemoveMemberRequestObject) (gen.RemoveMemberResponseObject, error) {
	ctx, span := h.tracer.Start(ctx, "accounts.remove_member",
		trace.WithAttributes(attribute.String("hugo.operation", "removeMember")))
	defer span.End()

	targetAcct, err := h.resolveTargetAccount(ctx, request.AccountId)
	if err != nil {
		h.logOutcome(ctx, logLevelForError(err), callerAccountID(ctx), "removeMember", outcomeForError(err))
		return nil, err
	}

	userID := strings.TrimSpace(request.UserId)
	if userID == "" {
		h.logOutcome(ctx, slog.LevelInfo, targetAcct.ID, "removeMember", "not_found")
		return nil, ports.ErrNotFound
	}

	now := h.clock.Now().UTC()
	var oldRoles []string

	err = h.withAccountMutationLock(ctx, targetAcct.ID, func() error {
		deviceIDs, devErr := h.listTargetDevices(ctx, targetAcct.ID)
		if devErr != nil {
			return devErr
		}
		return h.tx.InTx(ports.WithAccount(ctx, targetAcct.ID), func(txCtx context.Context) error {
			tenantTxCtx := ports.WithAccount(txCtx, targetAcct.ID)
			if lockErr := h.lockAccountInTx(tenantTxCtx, targetAcct.ID); lockErr != nil {
				return lockErr
			}

			membership, mErr := h.findMembership(tenantTxCtx, userID)
			if mErr != nil {
				return mErr
			}

			existingGrants, gErr := h.listUserGrants(tenantTxCtx, userID)
			if gErr != nil {
				return gErr
			}
			accountGrants := filterAccountGrants(existingGrants, targetAcct.ID)
			oldRoles = extractAccountRoles(accountGrants, targetAcct.ID)

			if hasRole(oldRoles, string(gen.AccountRoleOwner)) {
				hasOtherOwner, oErr := h.hasAnotherAccountOwner(tenantTxCtx, targetAcct.ID, userID)
				if oErr != nil {
					return oErr
				}
				if !hasOtherOwner {
					return httpx.Problem{
						Status: http.StatusConflict,
						Code:   httpx.CodeConflict,
						Detail: "cannot remove the last owner of an account",
					}
				}
			}

			for _, g := range accountGrants {
				if delErr := h.grants.Delete(tenantTxCtx, g.ID); delErr != nil && !errors.Is(delErr, ports.ErrNotFound) {
					return delErr
				}
			}
			if delErr := h.memberships.Delete(tenantTxCtx, membership.ID); delErr != nil {
				return delErr
			}

			if syncErr := h.syncCasbinRuleInTx(tenantTxCtx, userID, targetAcct.ID, nil); syncErr != nil {
				return syncErr
			}

			cmdPayload := MemberRemovedCommand{
				AccountID:    targetAcct.ID,
				UserID:       userID,
				MembershipID: membership.ID,
				RemovedAt:    now,
			}
			if request.Params.IdempotencyKey != nil {
				cmdPayload.IdempotencyKey = strings.TrimSpace(*request.Params.IdempotencyKey)
			}
			return h.enqueueAccountCommandToDevices(tenantTxCtx, targetAcct.ID, deviceIDs, CmdMemberRemoved, cmdPayload)
		})
	})
	if err != nil {
		h.logOutcome(ctx, logLevelForError(err), targetAcct.ID, "removeMember", outcomeForError(err))
		return nil, err
	}
	if auditErr := h.recordAudit(ctx, targetAcct.ID, "member.removed", "member", "ok"); auditErr != nil {
		h.logOutcome(ctx, slog.LevelWarn, targetAcct.ID, "removeMember", "audit_error")
	}

	if syncErr := h.syncEnforcerAfterCommit(ctx, userID, targetAcct.ID, oldRoles, nil); syncErr != nil {
		h.logOutcome(ctx, slog.LevelWarn, targetAcct.ID, "removeMember", "enforcer_sync_error")
	}

	h.logOutcome(ctx, slog.LevelInfo, targetAcct.ID, "removeMember", "ok")
	ver := buildinfo.FullVersion()
	return gen.RemoveMember204Response{
		Headers: gen.RemoveMember204ResponseHeaders{
			XHugoVersion: &ver,
		},
	}, nil
}

// --- Tenant resolution, validation, and Casbin / command helpers ---

func (h *Handler) resolveTargetAccount(ctx context.Context, rawTarget string) (corestore.Account, error) {
	callerAcct, err := ports.RequireAccount(ctx)
	if err != nil {
		return corestore.Account{}, err
	}

	target := strings.TrimSpace(rawTarget)
	if target == "" {
		return corestore.Account{}, ports.ErrNotFound
	}

	acct, err := h.accounts.Get(ctx, target)
	if errors.Is(err, ports.ErrNotFound) {
		acct, err = h.findAccountBySlug(ctx, target)
	}
	if err != nil {
		return corestore.Account{}, err
	}

	// Strict tenant isolation: another tenant's account always answers 404.
	if acct.ID != callerAcct {
		return corestore.Account{}, ports.ErrNotFound
	}
	return acct, nil
}

type slugGetter interface {
	GetBySlug(ctx context.Context, slug string) (corestore.Account, error)
}

type emailGetter interface {
	GetByEmail(ctx context.Context, email string) (corestore.User, error)
}

type userGrantsLister interface {
	ListByUser(ctx context.Context, userID string) ([]corestore.Grant, error)
}

func (h *Handler) findAccountBySlug(ctx context.Context, slug string) (corestore.Account, error) {
	if g, ok := h.accounts.(slugGetter); ok {
		return g.GetBySlug(ctx, slug)
	}
	page, err := h.accounts.List(ctx, ports.ListOpts{
		Limit:  1,
		Filter: map[string]string{"slug": strings.ToLower(strings.TrimSpace(slug))},
	})
	if err != nil {
		return corestore.Account{}, err
	}
	if len(page.Items) == 0 {
		return corestore.Account{}, ports.ErrNotFound
	}
	return page.Items[0], nil
}

func (h *Handler) findUserByEmail(ctx context.Context, email string) (corestore.User, error) {
	if g, ok := h.users.(emailGetter); ok {
		return g.GetByEmail(ctx, email)
	}
	page, err := h.users.List(ctx, ports.ListOpts{
		Limit:  1,
		Filter: map[string]string{"email": strings.ToLower(strings.TrimSpace(email))},
	})
	if err != nil {
		return corestore.User{}, err
	}
	if len(page.Items) == 0 {
		return corestore.User{}, ports.ErrNotFound
	}
	return page.Items[0], nil
}

func (h *Handler) listUserGrants(tenantCtx context.Context, userID string) ([]corestore.Grant, error) {
	if g, ok := h.grants.(userGrantsLister); ok {
		return g.ListByUser(tenantCtx, userID)
	}
	var out []corestore.Grant
	cursor := ""
	for {
		page, err := h.grants.List(tenantCtx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
			Filter: map[string]string{"user_id": userID},
		})
		if err != nil {
			return nil, err
		}
		out = append(out, page.Items...)
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	return out, nil
}

func (h *Handler) findMembership(tenantCtx context.Context, userID string) (corestore.Membership, error) {
	page, err := h.memberships.List(tenantCtx, ports.ListOpts{
		Limit:  1,
		Filter: map[string]string{"user_id": userID},
	})
	if err != nil {
		return corestore.Membership{}, err
	}
	if len(page.Items) == 0 {
		return corestore.Membership{}, ports.ErrNotFound
	}
	return page.Items[0], nil
}

func (h *Handler) hasAnotherAccountOwner(tenantCtx context.Context, accountID, excludeUserID string) (bool, error) {
	cursor := ""
	for {
		page, err := h.grants.List(tenantCtx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
			Filter: map[string]string{
				"role":       string(gen.AccountRoleOwner),
				"scope_type": scopeTypeAccount,
				"scope_id":   accountID,
			},
		})
		if err != nil {
			return false, err
		}
		for _, g := range page.Items {
			if g.UserID != excludeUserID {
				return true, nil
			}
		}
		if page.NextCursor == "" {
			return false, nil
		}
		cursor = page.NextCursor
	}
}

func (h *Handler) syncCasbinRuleInTx(ctx context.Context, userID, accountID string, desiredRoles []string) error {
	if h.casbinRules == nil {
		return nil
	}
	sub := authzenforcer.SubjectForUser(userID)
	dom := authzenforcer.DomainForAccount(accountID)

	desired := make(map[string]bool, len(desiredRoles))
	for _, r := range desiredRoles {
		desired[rolePrefix+r] = true
	}

	rules, err := h.casbinRules.List(ctx)
	if err != nil {
		return err
	}
	present := make(map[string]bool)
	for _, rule := range rules {
		if rule.PType != "g" || derefString(rule.V0) != sub || derefString(rule.V2) != dom {
			continue
		}
		v1 := derefString(rule.V1)
		if desired[v1] && !present[v1] {
			present[v1] = true
			continue
		}
		if err := h.casbinRules.Delete(ctx, rule.ID); err != nil && !errors.Is(err, ports.ErrNotFound) {
			return err
		}
	}
	for _, r := range desiredRoles {
		roleToken := rolePrefix + r
		if present[roleToken] {
			continue
		}
		v0, v1, v2 := sub, roleToken, dom
		if _, err := h.casbinRules.Add(ctx, corestore.CasbinRule{
			PType: "g",
			V0:    &v0,
			V1:    &v1,
			V2:    &v2,
		}); err != nil {
			return err
		}
	}
	return nil
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

type accountLockKey struct {
	scope     any
	accountID string
}

type accountLockEntry struct {
	mu   sync.Mutex
	refs int
}

var (
	accountLocksMu sync.Mutex
	accountLocks   = make(map[accountLockKey]*accountLockEntry)
)

func lockScopeID(tx ports.Tx, fallback *Handler) any {
	if store, ok := tx.(*corestore.Store); ok && store != nil {
		return store
	}
	return fallback
}

func acquireLocalAccountLock(scope any, accountID string) func() {
	key := accountLockKey{scope: scope, accountID: accountID}
	accountLocksMu.Lock()
	entry, ok := accountLocks[key]
	if !ok {
		entry = &accountLockEntry{}
		accountLocks[key] = entry
	}
	entry.refs++
	accountLocksMu.Unlock()

	entry.mu.Lock()
	var once sync.Once
	return func() {
		once.Do(func() {
			entry.mu.Unlock()
			accountLocksMu.Lock()
			entry.refs--
			if entry.refs == 0 {
				delete(accountLocks, key)
			}
			accountLocksMu.Unlock()
		})
	}
}

func accountAdvisoryLockKey(accountID string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte("hugo:accounts:acct:"))
	_, _ = h.Write([]byte(accountID))
	return int64(h.Sum64())
}

const pgAdvisoryXactLockCallbackName = "hugo:accounts:pg_advisory_xact_lock"

type pgAdvisoryXactLockKey struct{}

type pgAdvisoryXactLockState struct {
	key      int64
	acquired bool
}

var pgAdvisoryCallbackMu sync.Mutex

func ensurePostgresAdvisoryLockCallback(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	pgAdvisoryCallbackMu.Lock()
	defer pgAdvisoryCallbackMu.Unlock()
	if db.Callback().Query().Get(pgAdvisoryXactLockCallbackName) != nil {
		return nil
	}
	return db.Callback().Query().Before("gorm:query").Register(pgAdvisoryXactLockCallbackName, func(tx *gorm.DB) {
		if tx == nil || tx.Statement == nil || tx.Statement.Context == nil {
			return
		}
		state, ok := tx.Statement.Context.Value(pgAdvisoryXactLockKey{}).(*pgAdvisoryXactLockState)
		if !ok || state == nil || state.acquired {
			return
		}
		// Never run pg_advisory_xact_lock outside an active database transaction.
		if _, isTx := tx.Statement.ConnPool.(gorm.TxCommitter); !isTx {
			return
		}
		if _, err := tx.Statement.ConnPool.ExecContext(tx.Statement.Context, "SELECT pg_advisory_xact_lock($1)", state.key); err != nil {
			_ = tx.AddError(err)
			return
		}
		state.acquired = true
	})
}

// lockAccountInTx acquires a transaction-scoped PostgreSQL advisory lock
// (`SELECT pg_advisory_xact_lock($1)`) on the SAME active transaction
// connection inside h.tx.InTx so concurrent mutations across replicas serialize
// with 1 connection per request and zero session-lock pool leaks. On SQLite and
// in-memory stores, withAccountMutationLock's keyed in-process mutex provides
// equivalent per-account serialization.
func (h *Handler) lockAccountInTx(txCtx context.Context, accountID string) error {
	store, ok := h.tx.(*corestore.Store)
	if !ok || store == nil || store.Dialect() != corestore.DialectPostgres {
		return nil
	}
	state := &pgAdvisoryXactLockState{key: accountAdvisoryLockKey(accountID)}
	lockCtx := context.WithValue(ports.WithAccount(txCtx, accountID), pgAdvisoryXactLockKey{}, state)
	_, err := h.accounts.Get(lockCtx, accountID)
	if err != nil && !errors.Is(err, ports.ErrNotFound) {
		return err
	}
	if !state.acquired {
		return errors.New("accounts: failed to acquire transaction-scoped account advisory lock")
	}
	return nil
}

// withAccountMutationLock serializes mutations targeting the same accountID
// before entering h.tx.InTx using a ref-counted in-process keyed mutex (for
// SQLite, memory stores, and single-replica concurrency) plus any optional
// custom AccountLocker. Multi-replica PostgreSQL serialization is enforced
// inside h.tx.InTx on the same transaction connection via lockAccountInTx
// (`SELECT pg_advisory_xact_lock($1)`).
func (h *Handler) withAccountMutationLock(ctx context.Context, accountID string, fn func() error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	acct := strings.TrimSpace(accountID)
	if acct == "" {
		return fn()
	}

	releaseLocal := acquireLocalAccountLock(h.lockScope, acct)
	defer releaseLocal()

	if h.accountLocker != nil {
		releaseCustom, err := h.accountLocker.LockAccount(ctx, acct)
		if err != nil {
			return err
		}
		if releaseCustom != nil {
			defer releaseCustom()
		}
	}

	return fn()
}

func revokedRoles(oldRoles, newRoles []string) []string {
	if len(oldRoles) == 0 {
		return nil
	}
	newSet := make(map[string]bool, len(newRoles))
	for _, r := range newRoles {
		newSet[r] = true
	}
	var out []string
	for _, r := range oldRoles {
		if !newSet[r] {
			out = append(out, r)
		}
	}
	return out
}

func (h *Handler) evictRevokedRolesInMemory(ctx context.Context, sub, dom string, revoked []string) []error {
	var errs []error
	var se *casbin.SyncedEnforcer
	if provider, ok := h.enforcer.(syncedEnforcerProvider); ok {
		se = provider.Synced()
	}
	for _, r := range revoked {
		roleToken := rolePrefix + r
		if _, err := h.enforcer.RemoveGroupingPolicy(ctx, sub, roleToken, dom); err != nil {
			errs = append(errs, err)
			// Fall back to direct mutex-locked in-memory Casbin eviction so a
			// failing DB adapter cannot leave revoked privileges active locally.
			if se != nil {
				if _, memErr := se.SelfRemovePolicy("g", "g", []string{sub, roleToken, dom}); memErr != nil {
					errs = append(errs, memErr)
				}
			}
		} else if se != nil {
			// Ensure role links reflect removal immediately even if adapter returned false.
			_, _ = se.SelfRemovePolicy("g", "g", []string{sub, roleToken, dom})
		}
	}
	return errs
}

func (h *Handler) syncEnforcerAfterCommit(ctx context.Context, userID, accountID string, oldRoles, newRoles []string) error {
	if h.enforcer == nil {
		return nil
	}

	baseCtx := context.Background()
	if ctx != nil {
		baseCtx = context.WithoutCancel(ctx)
	}
	syncCtx, cancel := context.WithTimeout(baseCtx, postCommitSyncTimeout)
	defer cancel()

	sub := authzenforcer.SubjectForUser(userID)
	dom := authzenforcer.DomainForAccount(accountID)
	revoked := revokedRoles(oldRoles, newRoles)

	var errs []error
	if h.casbinRules != nil {
		if err := h.enforcer.ReloadPolicy(syncCtx); err != nil {
			errs = append(errs, err)
			// Fail safe on reload error: immediately evict revoked/demoted roles
			// from the local in-memory enforcer so stale elevated access is never
			// retained, then still broadcast NotifyChange to peer replicas.
			errs = append(errs, h.evictRevokedRolesInMemory(syncCtx, sub, dom, revoked)...)
		}
		if err := h.enforcer.NotifyChange(syncCtx); err != nil {
			errs = append(errs, err)
		}
		return errors.Join(errs...)
	}

	errs = append(errs, h.evictRevokedRolesInMemory(syncCtx, sub, dom, revoked)...)
	for _, r := range newRoles {
		if _, err := h.enforcer.AddGroupingPolicy(syncCtx, sub, rolePrefix+r, dom); err != nil {
			errs = append(errs, err)
		}
	}
	if err := h.enforcer.NotifyChange(syncCtx); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func (h *Handler) listTargetDevices(ctx context.Context, accountID string) ([]string, error) {
	if h.commands == nil || h.devices == nil {
		return nil, nil
	}
	return h.devices.ListAccountDeviceIDs(ctx, accountID)
}

func (h *Handler) enqueueAccountCommandToDevices(ctx context.Context, accountID string, deviceIDs []string, cmdType string, payload any) error {
	if h.commands == nil || len(deviceIDs) == 0 {
		return nil
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	tenantCtx := ports.WithAccount(ctx, accountID)
	for _, devID := range deviceIDs {
		devID = strings.TrimSpace(devID)
		if devID == "" {
			continue
		}
		if _, err := h.commands.Enqueue(tenantCtx, devID, cmdType, encoded); err != nil {
			return err
		}
	}
	return nil
}

// sanitizeAuditActor ensures audit rows (especially auth refusal rows) never
// persist a raw caller email address, matching internal/authz/enforcer.
func sanitizeAuditActor(actor string) string {
	trimmed := strings.TrimSpace(actor)
	if trimmed == "" || strings.Contains(trimmed, "@") {
		return "user:redacted"
	}
	return trimmed
}

func (h *Handler) recordAudit(ctx context.Context, accountID, action, target, outcome string) error {
	if h.auditor == nil {
		return nil
	}
	baseCtx := context.Background()
	if ctx != nil {
		baseCtx = context.WithoutCancel(ctx)
	}
	auditCtx, cancel := context.WithTimeout(baseCtx, postCommitSyncTimeout)
	defer cancel()
	return h.auditor.RecordAccountAudit(auditCtx, AuditEvent{
		At:        h.clock.Now().UTC(),
		AccountID: accountID,
		Actor:     sanitizeAuditActor(actorSubject(ctx)),
		Action:    action,
		Target:    target,
		Outcome:   outcome,
	})
}

func (h *Handler) logOutcome(ctx context.Context, level slog.Level, accountID, op, outcome string) {
	if h == nil || h.logger == nil {
		return
	}
	h.logger.LogAttrs(ctx, level, logEventName,
		slog.String("service", h.serviceName),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
		slog.String("account_id", accountID),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("op", op),
		slog.String("outcome", outcome),
	)
}

func parseUpdateAccountBody(body *gen.UpdateAccountJSONRequestBody) (name *string, slug *string, err error) {
	if body == nil || len(*body) == 0 {
		return nil, nil, &httpx.FieldError{
			Field:   "/",
			Message: "request body must specify at least one mutable field (name or slug)",
		}
	}

	keys := sortedKeys(*body)
	for _, k := range keys {
		raw := (*body)[k]
		switch k {
		case "name":
			s, ok := raw.(string)
			if !ok {
				return nil, nil, &httpx.FieldError{Field: "/name", Message: "name must be a string"}
			}
			trimmed := strings.TrimSpace(s)
			if trimmed == "" || len(trimmed) > maxAccountNameLen {
				return nil, nil, &httpx.FieldError{
					Field:   "/name",
					Message: fmt.Sprintf("name must be between 1 and %d characters", maxAccountNameLen),
				}
			}
			name = &trimmed
		case "slug":
			s, ok := raw.(string)
			if !ok {
				return nil, nil, &httpx.FieldError{Field: "/slug", Message: "slug must be a string"}
			}
			trimmed := strings.TrimSpace(s)
			if len(trimmed) < minAccountSlugLen || len(trimmed) > maxAccountSlugLen || !accountSlugRe.MatchString(trimmed) {
				return nil, nil, &httpx.FieldError{
					Field:   "/slug",
					Message: "slug must be 2 to 64 lowercase alphanumeric characters or hyphens",
				}
			}
			slug = &trimmed
		case "id", "plan_id", "created_at":
			return nil, nil, &httpx.FieldError{
				Field:   "/" + k,
				Message: fmt.Sprintf("%s is immutable and cannot be modified via updateAccount", k),
			}
		default:
			return nil, nil, &httpx.FieldError{
				Field:   "/" + k,
				Message: fmt.Sprintf("unknown field %q", k),
			}
		}
	}

	if name == nil && slug == nil {
		return nil, nil, &httpx.FieldError{
			Field:   "/",
			Message: "request body must specify at least one mutable field (name or slug)",
		}
	}
	return name, slug, nil
}

type parsedInvite struct {
	email       string
	role        gen.AccountRole
	displayName string
	authType    gen.AccountAuthType
}

func parseInviteMemberBody(body *gen.InviteMemberJSONRequestBody) (parsedInvite, error) {
	if body == nil || len(*body) == 0 {
		return parsedInvite{}, &httpx.FieldError{
			Field:   "/email",
			Message: "email is required",
		}
	}

	for _, k := range sortedKeys(*body) {
		switch k {
		case "email", "role", "display_name", "auth_type":
		default:
			return parsedInvite{}, &httpx.FieldError{
				Field:   "/" + k,
				Message: fmt.Sprintf("unknown field %q", k),
			}
		}
	}

	rawEmail, hasEmail := (*body)["email"]
	if !hasEmail {
		return parsedInvite{}, &httpx.FieldError{Field: "/email", Message: "email is required"}
	}
	emailStr, ok := rawEmail.(string)
	if !ok {
		return parsedInvite{}, &httpx.FieldError{Field: "/email", Message: "email must be a string"}
	}
	email, err := normalizeAndValidateEmail(emailStr)
	if err != nil {
		return parsedInvite{}, err
	}

	rawRole, hasRole := (*body)["role"]
	if !hasRole {
		return parsedInvite{}, &httpx.FieldError{Field: "/role", Message: "role is required"}
	}
	roleStr, ok := rawRole.(string)
	if !ok {
		return parsedInvite{}, &httpx.FieldError{Field: "/role", Message: "role must be a string"}
	}
	role, err := validateAccountRole(roleStr)
	if err != nil {
		return parsedInvite{}, err
	}

	out := parsedInvite{
		email:    email,
		role:     role,
		authType: gen.AccountAuthTypeOidc,
	}

	if rawDN, hasDN := (*body)["display_name"]; hasDN && rawDN != nil {
		dn, ok := rawDN.(string)
		if !ok {
			return parsedInvite{}, &httpx.FieldError{Field: "/display_name", Message: "display_name must be a string"}
		}
		dn = strings.TrimSpace(dn)
		if len(dn) > maxDisplayNameLen {
			return parsedInvite{}, &httpx.FieldError{
				Field:   "/display_name",
				Message: fmt.Sprintf("display_name must be at most %d characters", maxDisplayNameLen),
			}
		}
		out.displayName = dn
	}

	if rawAT, hasAT := (*body)["auth_type"]; hasAT && rawAT != nil {
		atStr, ok := rawAT.(string)
		if !ok {
			return parsedInvite{}, &httpx.FieldError{Field: "/auth_type", Message: "auth_type must be a string"}
		}
		at, valid := validAuthTypes[strings.ToLower(strings.TrimSpace(atStr))]
		if !valid {
			return parsedInvite{}, &httpx.FieldError{
				Field:   "/auth_type",
				Message: "auth_type must be one of local, oidc, scim",
			}
		}
		out.authType = at
	}

	return out, nil
}

func parseUpdateMemberRoleBody(body *gen.UpdateMemberRoleJSONRequestBody) (gen.AccountRole, error) {
	if body == nil || len(*body) == 0 {
		return "", &httpx.FieldError{Field: "/role", Message: "role is required"}
	}
	for _, k := range sortedKeys(*body) {
		if k != "role" {
			return "", &httpx.FieldError{
				Field:   "/" + k,
				Message: fmt.Sprintf("unknown field %q", k),
			}
		}
	}
	rawRole, ok := (*body)["role"]
	if !ok {
		return "", &httpx.FieldError{Field: "/role", Message: "role is required"}
	}
	roleStr, ok := rawRole.(string)
	if !ok {
		return "", &httpx.FieldError{Field: "/role", Message: "role must be a string"}
	}
	return validateAccountRole(roleStr)
}

func validateAccountRole(raw string) (gen.AccountRole, error) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	role, ok := canonicalAccountRoles[trimmed]
	if !ok {
		return "", &httpx.FieldError{
			Field:   "/role",
			Message: "role must be one of owner, admin, member, viewer, approver",
		}
	}
	return role, nil
}

func normalizeAndValidateEmail(raw string) (string, error) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" || len(trimmed) > maxEmailLen || strings.ContainsAny(trimmed, " \t\r\n") {
		return "", &httpx.FieldError{Field: "/email", Message: "email must be a valid email address"}
	}
	parsed, err := mail.ParseAddress(trimmed)
	if err != nil || parsed == nil || strings.ToLower(parsed.Address) != trimmed {
		return "", &httpx.FieldError{Field: "/email", Message: "email must be a valid email address"}
	}
	local, domain, ok := strings.Cut(trimmed, "@")
	if !ok || local == "" || domain == "" || !strings.Contains(domain, ".") || strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") {
		return "", &httpx.FieldError{Field: "/email", Message: "email must be a valid email address"}
	}
	return trimmed, nil
}

func accountToGen(a corestore.Account) gen.Account {
	id := a.ID
	name := a.Name
	slug := a.Slug
	planID := a.PlanID
	createdAt := a.CreatedAt.UTC()
	return gen.Account{
		Id:        &id,
		Name:      &name,
		Slug:      &slug,
		PlanId:    &planID,
		CreatedAt: &createdAt,
	}
}

func memberToGen(u corestore.User, m corestore.Membership, roles []string) gen.Account {
	userID := u.ID
	membershipID := m.ID
	email := openapi_types.Email(u.Email)
	createdAt := m.CreatedAt.UTC()
	name := u.Email
	var displayName *string
	if u.DisplayName != nil && strings.TrimSpace(*u.DisplayName) != "" {
		dn := strings.TrimSpace(*u.DisplayName)
		displayName = &dn
		name = dn
	}

	out := gen.Account{
		Id:           &userID,
		UserId:       &userID,
		MembershipId: &membershipID,
		Name:         &name,
		DisplayName:  displayName,
		Email:        &email,
		CreatedAt:    &createdAt,
	}
	if at, ok := validAuthTypes[strings.ToLower(strings.TrimSpace(u.AuthType))]; ok {
		out.AuthType = &at
	}
	if st, ok := validUserStatuses[strings.ToLower(strings.TrimSpace(u.Status))]; ok {
		out.Status = &st
	}

	sortedRoles := sortCanonicalRoles(roles)
	if len(sortedRoles) > 0 {
		primary := gen.AccountRole(sortedRoles[0])
		out.Role = &primary
		genRoles := make([]gen.AccountRoles, 0, len(sortedRoles))
		for _, r := range sortedRoles {
			genRoles = append(genRoles, gen.AccountRoles(r))
		}
		out.Roles = &genRoles
	}
	return out
}

func filterAccountGrants(grants []corestore.Grant, accountID string) []corestore.Grant {
	out := make([]corestore.Grant, 0, len(grants))
	for _, g := range grants {
		if g.ScopeType == scopeTypeAccount && g.ScopeID == accountID {
			out = append(out, g)
		}
	}
	return out
}

func extractAccountRoles(grants []corestore.Grant, accountID string) []string {
	seen := make(map[string]bool)
	var roles []string
	for _, g := range grants {
		if g.ScopeType != scopeTypeAccount || g.ScopeID != accountID {
			continue
		}
		r := strings.ToLower(strings.TrimSpace(g.Role))
		if _, ok := canonicalAccountRoles[r]; !ok || seen[r] {
			continue
		}
		seen[r] = true
		roles = append(roles, r)
	}
	return sortCanonicalRoles(roles)
}

func sortCanonicalRoles(roles []string) []string {
	cp := append([]string(nil), roles...)
	sort.Slice(cp, func(i, j int) bool {
		oi, okI := roleOrder[cp[i]]
		oj, okJ := roleOrder[cp[j]]
		if okI && okJ && oi != oj {
			return oi < oj
		}
		return cp[i] < cp[j]
	})
	return cp
}

func hasRole(roles []string, target string) bool {
	for _, r := range roles {
		if r == target {
			return true
		}
	}
	return false
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func callerAccountID(ctx context.Context) string {
	acct, _ := ports.AccountFromContext(ctx)
	return acct
}

func actorSubject(ctx context.Context) string {
	if p, ok := authzenforcer.PrincipalFromContext(ctx); ok && strings.TrimSpace(p.Subject) != "" {
		return p.Subject
	}
	return "system"
}

func actorGrantSource(ctx context.Context) string {
	if p, ok := authzenforcer.PrincipalFromContext(ctx); ok && strings.TrimSpace(p.UserID) != "" {
		return "user:" + p.UserID
	}
	return "api:accounts"
}

func errIsNotFound(err error) bool {
	return errors.Is(err, ports.ErrNotFound)
}

func logLevelForError(err error) slog.Level {
	if httpx.MapError(err).Status >= http.StatusInternalServerError {
		return slog.LevelWarn
	}
	return slog.LevelInfo
}

func outcomeForError(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, ports.ErrNotFound):
		return "not_found"
	case errors.Is(err, ports.ErrConflict):
		return "conflict"
	case errors.Is(err, ports.ErrInvalidInput):
		return "validation_failed"
	case errors.Is(err, ports.ErrMissingAccount):
		return "unauthenticated"
	case errors.Is(err, ports.ErrBotOffline):
		return "bot_offline"
	default:
		var prob httpx.Problem
		if errors.As(err, &prob) && prob.Code != "" {
			return prob.Code
		}
		return "error"
	}
}

// --- ServerInterface wrapper and hugo-cloud composition root wiring ---

// accountsServer wraps a base gen.ServerInterface to serve the 6 accounts
// operations through Handler (with RFC 8288 Link pagination headers and
// Idempotency-Key deduplication on mutations) while delegating every other
// OpenAPI operation to base.
type accountsServer struct {
	gen.ServerInterface
	handler     *Handler
	strict      gen.ServerInterface
	idempotency func(http.Handler) http.Handler

	base gen.ServerInterface
	app  *app.App
	once sync.Once
}

// WrapServer composes h onto base so all 6 account and member operations are
// served by h while every other OpenAPI operation delegates to base.
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newAccountsServer(base, h, nil)
	s.resolve()
	return s
}

func newAccountsServer(base gen.ServerInterface, h *Handler, a *app.App) *accountsServer {
	if prev, ok := base.(*accountsServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	strict := gen.NewStrictHandlerWithOptions(strictAccountsAdapter{handler: h}, nil, gen.StrictHTTPServerOptions{
		RequestErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		},
		ResponseErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			httpx.FromError(w, r, err)
		},
	})

	var idemMW func(http.Handler) http.Handler
	if h != nil {
		repo := h.idempotencyRepo
		if repo == nil {
			repo = corefakes.NewMemoryRepo(
				httpx.IdempotencyRecordID,
				corefakes.WithClone(httpx.CloneIdempotencyRecord),
			)
		}
		idemMW = httpx.Idempotency(httpx.IdempotencyConfig{
			Repo:  repo,
			Clock: h.clock,
		})
	}

	return &accountsServer{
		handler:     h,
		strict:      strict,
		idempotency: idemMW,
		base:        base,
		app:         a,
	}
}

func (s *accountsServer) resolve() {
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

func (s *accountsServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *accountsServer) serveMutation(w http.ResponseWriter, r *http.Request, fn http.HandlerFunc) {
	if s.idempotency != nil {
		s.idempotency(fn).ServeHTTP(w, r)
		return
	}
	fn.ServeHTTP(w, r)
}

func (s *accountsServer) GetAccount(w http.ResponseWriter, r *http.Request, accountId string) {
	buildinfo.WriteHealthHeader(w)
	s.strict.GetAccount(w, r, accountId)
}

func (s *accountsServer) GetAccountSummary(w http.ResponseWriter, r *http.Request, accountId string) {
	buildinfo.WriteHealthHeader(w)
	s.strict.GetAccountSummary(w, r, accountId)
}

func (s *accountsServer) UpdateAccount(w http.ResponseWriter, r *http.Request, accountId string, params gen.UpdateAccountParams) {
	buildinfo.WriteHealthHeader(w)
	s.serveMutation(w, r, func(rw http.ResponseWriter, req *http.Request) {
		s.strict.UpdateAccount(rw, req, accountId, params)
	})
}

func (s *accountsServer) ListMembers(w http.ResponseWriter, r *http.Request, accountId string, params gen.ListMembersParams) {
	buildinfo.WriteHealthHeader(w)
	resp, err := s.handler.ListMembers(r.Context(), gen.ListMembersRequestObject{
		AccountId: accountId,
		Params:    params,
	})
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	if okResp, ok := resp.(gen.ListMembers200JSONResponse); ok && okResp.Body.NextCursor != nil && *okResp.Body.NextCursor != "" {
		httpx.WriteNextLink(w, r, *okResp.Body.NextCursor)
	}
	if err := resp.VisitListMembersResponse(w); err != nil {
		httpx.FromError(w, r, err)
	}
}

func (s *accountsServer) InviteMember(w http.ResponseWriter, r *http.Request, accountId string, params gen.InviteMemberParams) {
	buildinfo.WriteHealthHeader(w)
	s.serveMutation(w, r, func(rw http.ResponseWriter, req *http.Request) {
		s.strict.InviteMember(rw, req, accountId, params)
	})
}

func (s *accountsServer) UpdateMemberRole(w http.ResponseWriter, r *http.Request, accountId string, userId string, params gen.UpdateMemberRoleParams) {
	buildinfo.WriteHealthHeader(w)
	s.serveMutation(w, r, func(rw http.ResponseWriter, req *http.Request) {
		s.strict.UpdateMemberRole(rw, req, accountId, userId, params)
	})
}

func (s *accountsServer) RemoveMember(w http.ResponseWriter, r *http.Request, accountId string, userId string, params gen.RemoveMemberParams) {
	buildinfo.WriteHealthHeader(w)
	s.serveMutation(w, r, func(rw http.ResponseWriter, req *http.Request) {
		s.strict.RemoveMember(rw, req, accountId, userId, params)
	})
}

// strictAccountsAdapter embeds gen.StrictServerInterface (nil for unrelated
// operations) and implements the 6 accounts strict-server methods so
// gen.NewStrictHandlerWithOptions can decode bodies and visit typed responses.
type strictAccountsAdapter struct {
	gen.StrictServerInterface
	handler *Handler
}

func (a strictAccountsAdapter) GetAccount(ctx context.Context, req gen.GetAccountRequestObject) (gen.GetAccountResponseObject, error) {
	return a.handler.GetAccount(ctx, req)
}

func (a strictAccountsAdapter) GetAccountSummary(ctx context.Context, req gen.GetAccountSummaryRequestObject) (gen.GetAccountSummaryResponseObject, error) {
	return a.handler.GetAccountSummary(ctx, req)
}

func (a strictAccountsAdapter) UpdateAccount(ctx context.Context, req gen.UpdateAccountRequestObject) (gen.UpdateAccountResponseObject, error) {
	return a.handler.UpdateAccount(ctx, req)
}

func (a strictAccountsAdapter) ListMembers(ctx context.Context, req gen.ListMembersRequestObject) (gen.ListMembersResponseObject, error) {
	return a.handler.ListMembers(ctx, req)
}

func (a strictAccountsAdapter) InviteMember(ctx context.Context, req gen.InviteMemberRequestObject) (gen.InviteMemberResponseObject, error) {
	return a.handler.InviteMember(ctx, req)
}

func (a strictAccountsAdapter) UpdateMemberRole(ctx context.Context, req gen.UpdateMemberRoleRequestObject) (gen.UpdateMemberRoleResponseObject, error) {
	return a.handler.UpdateMemberRole(ctx, req)
}

func (a strictAccountsAdapter) RemoveMember(ctx context.Context, req gen.RemoveMemberRequestObject) (gen.RemoveMemberResponseObject, error) {
	return a.handler.RemoveMember(ctx, req)
}

type gormDeviceLister struct {
	db      *gorm.DB
	dialect corestore.Dialect
}

func newGORMDeviceLister(db *gorm.DB, dialect corestore.Dialect) DeviceLister {
	if db == nil {
		return nil
	}
	return &gormDeviceLister{db: db, dialect: dialect}
}

// isMissingTableError matches only genuine SQL undefined-table errors
// (PostgreSQL 42P01 / SQLite "no such table") so real DB, connection,
// permission, or timeout errors are never swallowed.
func isMissingTableError(err error) bool {
	if err == nil {
		return false
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == "42P01"
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such table") ||
		(strings.Contains(msg, "relation ") && strings.Contains(msg, " does not exist"))
}

func (l *gormDeviceLister) ListAccountDeviceIDs(ctx context.Context, accountID string) ([]string, error) {
	if l == nil || l.db == nil {
		return nil, nil
	}
	acct := strings.TrimSpace(accountID)
	if acct == "" {
		return nil, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	var rawIDs []string
	err := l.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if l.dialect == corestore.DialectPostgres {
			if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", acct).Error; err != nil {
				return err
			}
		}
		return tx.Table("devices").
			Where("account_id = ? AND revoked_at IS NULL", acct).
			Order("id ASC").
			Pluck("id", &rawIDs).Error
	})
	if err != nil {
		if isMissingTableError(err) {
			return nil, nil
		}
		return nil, err
	}

	out := make([]string, 0, len(rawIDs))
	for _, id := range rawIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out, nil
}

// WireApp wires the 6 accounts API handlers into hugo-cloud's API App from
// cmd/hugo-cloud/wire.go whenever core.store is registered.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}

	rawStore, ok := a.Repos.Lookup("core.store")
	if !ok {
		return
	}
	store, ok := rawStore.(*corestore.Store)
	if !ok || store == nil {
		return
	}

	var syncer PolicySyncer
	if rawEnf, found := a.Repos.Lookup("authz.enforcer"); found {
		if ps, ok := rawEnf.(PolicySyncer); ok {
			syncer = ps
		}
	}

	// approvals.OpenGORM performs no network/DB I/O at startup, preserving
	// corestore.OpenLazy compatibility; missing-table handling happens lazily.
	var auditor AuditRecorder
	if store.DB() != nil {
		if appStore, appErr := approvals.OpenGORM(store.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); appErr == nil {
			auditor = &auditChainAdapter{chain: appStore.AuditChain()}
		}
	}

	var tracer trace.Tracer
	if a.Telemetry != nil && a.Telemetry.TracerProvider != nil {
		tracer = a.Telemetry.TracerProvider.Tracer(tracerName)
	}

	var devices DeviceLister
	if rawDevs, found := a.Repos.Lookup("accounts.devices"); found {
		if dl, ok := rawDevs.(DeviceLister); ok {
			devices = dl
		}
	}
	if devices == nil && store.DB() != nil {
		devices = newGORMDeviceLister(store.DB(), store.Dialect())
	}

	h, err := NewHandler(Config{
		Tx:              store,
		Accounts:        store.Accounts(),
		Users:           store.Users(),
		Memberships:     store.Memberships(),
		Grants:          store.Grants(),
		CasbinRules:     store.CasbinRules(),
		Enforcer:        syncer,
		Commands:        a.Commands,
		Forwarder:       a.Forwarder,
		Devices:         devices,
		IdempotencyRepo: a.Repos.Idempotency,
		Auditor:         auditor,
		Clock:           a.Clock,
		Logger:          a.Logger,
		Tracer:          tracer,
		ServiceName:     a.Config.ServiceName,
	})
	if err != nil {
		if a.Logger != nil {
			a.Logger.LogAttrs(context.Background(), slog.LevelError, logEventName,
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "wire_handler_failed"),
			)
		}
		return
	}

	srv := newAccountsServer(a.Server, h, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
	a.Repos.Register("api.accounts", h)
}

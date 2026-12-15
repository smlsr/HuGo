package enforcer

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	openapi_types "github.com/oapi-codegen/runtime/types"
	"go.opentelemetry.io/otel/metric"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// MeHandler implements the OpenAPI `getMe` (`GET /api/v1/me`) and
// `getMyPermissions` (`GET /api/v1/me/permissions`) operations using the
// generated `gen.Me` and `gen.MyPermissions` response types and the shared
// Casbin Enforcer.
type MeHandler struct {
	enforcer *Enforcer
	logger   *slog.Logger
	store    *corestore.Store
}

// NewMeHandler constructs a MeHandler backed by enf.
func NewMeHandler(enf *Enforcer, logger *slog.Logger) *MeHandler {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &MeHandler{
		enforcer: enf,
		logger:   logger,
	}
}

// SetStore attaches an optional core.Store so GetMe can enrich the response
// with explicit `account_kind`, `membership_type` (`individual` vs `member`),
// active org details, and user memberships (`CR-030`).
func (h *MeHandler) SetStore(store *corestore.Store) {
	if h == nil {
		return
	}
	h.store = store
}

// GetMe handles `GET /api/v1/me`, returning the authenticated caller's identity
// and active tenant account context as the generated `gen.Me` response type.
func (h *MeHandler) GetMe(w http.ResponseWriter, r *http.Request) {
	principal, ok := PrincipalFromContext(r.Context())
	if !ok {
		httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, ErrUnauthenticated)
		return
	}

	payload := gen.Me{
		Id:        principal.UserID,
		UserId:    principal.UserID,
		Sub:       principal.Subject,
		Email:     openapi_types.Email(principal.Email),
		AccountId: principal.AccountID,
		Acct:      principal.AccountID,
		Domain:    principal.Domain(),
	}
	if principal.DisplayName != "" {
		dn := principal.DisplayName
		name := principal.DisplayName
		payload.DisplayName = &dn
		payload.Name = &name
	}
	if principal.AccountSlug != "" {
		slug := principal.AccountSlug
		payload.AccountSlug = &slug
	}
	if principal.SessionID != "" {
		sid := principal.SessionID
		payload.SessionId = &sid
	}

	h.enrichMeTenancy(r.Context(), principal, &payload)

	w.Header().Set("Cache-Control", "no-store")
	_ = httpx.WriteJSON(w, http.StatusOK, payload)
}

func (h *MeHandler) enrichMeTenancy(ctx context.Context, principal Principal, payload *gen.Me) {
	if h == nil || h.store == nil || payload == nil {
		return
	}
	accountID := strings.TrimSpace(principal.AccountID)
	userID := strings.TrimSpace(principal.UserID)

	activeKind := corestore.AccountKindPersonal
	if accountID != "" {
		if k, err := h.store.GetAccountKind(ctx, accountID); err == nil {
			activeKind = k
		}
		if acct, err := h.store.Accounts().Get(ctx, accountID); err == nil {
			if payload.AccountSlug == nil && strings.TrimSpace(acct.Slug) != "" {
				slug := strings.TrimSpace(acct.Slug)
				payload.AccountSlug = &slug
			}
			planID := strings.ToLower(strings.TrimSpace(acct.PlanID))
			if planID != "" {
				payload.PlanId = &planID
				planName := h.lookupPlanDisplayName(ctx, planID)
				if planName != "" {
					payload.PlanName = &planName
				}
				blocked := corestore.IsBlockedPlanID(planID)
				payload.AccountBlocked = &blocked
			}
			if activeKind == corestore.AccountKindOrg {
				oid := acct.ID
				oname := acct.Name
				oslug := acct.Slug
				payload.OrgId = &oid
				payload.OrgName = &oname
				payload.OrgSlug = &oslug
			}
		}
	}
	if userID != "" && (payload.AccountBlocked == nil || !*payload.AccountBlocked) {
		if personalBlocked, blkErr := h.store.HasBlockedPersonalAccount(ctx, userID); blkErr == nil && personalBlocked {
			blocked := true
			blockedID := corestore.BlockedPlanID
			blockedName := h.lookupPlanDisplayName(ctx, blockedID)
			if blockedName == "" {
				blockedName = corestore.BlockedPlanName
			}
			payload.AccountBlocked = &blocked
			payload.PlanId = &blockedID
			payload.PlanName = &blockedName
		}
	}

	ak := gen.MeAccountKind(activeKind)
	mt := gen.MeMembershipType(corestore.MembershipTypeForAccountKind(activeKind))
	payload.AccountKind = &ak
	payload.MembershipType = &mt

	if userID == "" || h.store.DB() == nil {
		return
	}

	if corestore.HasTable(h.store.DB(), "user_password_credentials") {
		var credCount int64
		if err := h.store.DB().WithContext(ctx).
			Table("user_password_credentials").
			Where("user_id = ?", userID).
			Count(&credCount).Error; err == nil {
			hasPw := credCount > 0
			payload.HasPassword = &hasPw
		}
	}

	type membershipRow struct {
		AccountID   string `gorm:"column:account_id"`
		AccountName string `gorm:"column:account_name"`
		AccountSlug string `gorm:"column:account_slug"`
		Role        string `gorm:"column:role"`
	}
	var rows []membershipRow
	roleByAcct := make(map[string]string)

	if h.store.Dialect() == corestore.DialectPostgres {
		_ = h.store.InTx(ctx, func(txCtx context.Context) error {
			db := h.store.TxDB(txCtx)
			var allAccts []corestore.Account
			if err := db.Table("accounts").Order("slug ASC").Find(&allAccts).Error; err != nil {
				return err
			}
			for _, a := range allAccts {
				aid := strings.TrimSpace(a.ID)
				if aid == "" {
					continue
				}
				if err := db.Exec("SELECT set_config('app.account_id', ?, true)", aid).Error; err != nil {
					return err
				}
				var memCnt int64
				if err := db.Table("memberships").Where("account_id = ? AND user_id = ?", aid, userID).Count(&memCnt).Error; err != nil || memCnt == 0 {
					continue
				}
				var grantRoles []string
				_ = db.Table("grants").Where("account_id = ? AND user_id = ?", aid, userID).Pluck("role", &grantRoles).Error
				best := ""
				for _, gr := range grantRoles {
					rname := strings.ToLower(strings.TrimSpace(gr))
					if rname == "" {
						continue
					}
					if best == "" || rolePrecedence(rname) < rolePrecedence(best) {
						best = rname
					}
				}
				if best != "" {
					roleByAcct[aid] = best
				}
				rows = append(rows, membershipRow{
					AccountID:   aid,
					AccountName: strings.TrimSpace(a.Name),
					AccountSlug: strings.TrimSpace(a.Slug),
					Role:        best,
				})
			}
			return nil
		})
	} else {
		err := h.store.DB().WithContext(ctx).
			Table("memberships AS m").
			Select("m.account_id AS account_id, a.name AS account_name, a.slug AS account_slug, COALESCE(MIN(g.role), 'member') AS role").
			Joins("JOIN accounts AS a ON a.id = m.account_id").
			Joins("LEFT JOIN grants AS g ON g.account_id = m.account_id AND g.user_id = m.user_id").
			Where("m.user_id = ?", userID).
			Group("m.account_id, a.name, a.slug").
			Order("a.slug ASC").
			Scan(&rows).Error
		if err != nil {
			return
		}
		var grantRows []struct {
			AccountID string `gorm:"column:account_id"`
			Role      string `gorm:"column:role"`
		}
		_ = h.store.DB().WithContext(ctx).
			Table("grants").
			Select("account_id, role").
			Where("user_id = ?", userID).
			Find(&grantRows).Error
		for _, gr := range grantRows {
			aid := strings.TrimSpace(gr.AccountID)
			rname := strings.ToLower(strings.TrimSpace(gr.Role))
			if prev, ok := roleByAcct[aid]; !ok || rolePrecedence(rname) < rolePrecedence(prev) {
				roleByAcct[aid] = rname
			}
		}
	}
	if len(rows) == 0 {
		return
	}

	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, strings.TrimSpace(r.AccountID))
	}
	kinds, _ := h.store.ListAccountKinds(ctx, ids)

	summaries := make([]gen.UserMembershipSummary, 0, len(rows))
	for _, r := range rows {
		aid := strings.TrimSpace(r.AccountID)
		k := kinds[aid]
		if k == "" {
			k = corestore.AccountKindPersonal
		}
		grantRole := roleByAcct[aid]
		if grantRole == "" {
			grantRole = strings.TrimSpace(r.Role)
		}
		if grantRole == "" {
			grantRole = "member"
		}
		summaries = append(summaries, gen.UserMembershipSummary{
			AccountId:      aid,
			AccountName:    strings.TrimSpace(r.AccountName),
			AccountSlug:    strings.TrimSpace(r.AccountSlug),
			AccountKind:    gen.UserMembershipSummaryAccountKind(k),
			MembershipType: gen.UserMembershipSummaryMembershipType(corestore.MembershipTypeForAccountKind(k)),
			Role:           grantRole,
		})
		if aid == accountID && k == corestore.AccountKindOrg {
			rCopy := grantRole
			payload.OrgRole = &rCopy
		}
	}
	payload.Memberships = &summaries
}

func rolePrecedence(role string) int {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "owner":
		return 0
	case "admin":
		return 1
	case "member":
		return 2
	case "approver":
		return 3
	case "viewer":
		return 4
	default:
		return 5
	}
}

// GetMyPermissions handles `GET /api/v1/me/permissions`, returning all `(obj,
// act)` capability pairs allowed for the caller in their active tenant domain
// as the generated `gen.MyPermissions` response type, evaluated by the same
// Casbin Enforcer that enforces every protected route.
func (h *MeHandler) GetMyPermissions(w http.ResponseWriter, r *http.Request) {
	principal, ok := PrincipalFromContext(r.Context())
	if !ok {
		httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, ErrUnauthenticated)
		return
	}
	if h == nil || h.enforcer == nil {
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("authorization enforcer unavailable"))
		return
	}

	perms, err := h.enforcer.AllowedPermissions(r.Context(), principal.Subject, principal.Domain())
	if err != nil {
		h.logger.LogAttrs(r.Context(), slog.LevelError, "auth.auth_enforcer",
			slog.String("account_id", principal.AccountID),
			slog.String("bot_id", ""),
			slog.String("run_id", ""),
			slog.String("outcome", "permissions_eval_error"),
		)
		httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to evaluate permissions"))
		return
	}

	items := make([]gen.PermissionPair, 0, len(perms))
	for _, p := range perms {
		items = append(items, gen.PermissionPair{
			Obj: p.Obj,
			Act: p.Act,
		})
	}

	payload := gen.MyPermissions{
		Sub:         principal.Subject,
		AccountId:   principal.AccountID,
		Domain:      principal.Domain(),
		Permissions: items,
	}

	w.Header().Set("Cache-Control", "no-store")
	_ = httpx.WriteJSON(w, http.StatusOK, payload)
}

// meServer wraps a base gen.ServerInterface to serve GetMe and
// GetMyPermissions while delegating every other OpenAPI operation to base.
type meServer struct {
	gen.ServerInterface
	handler *MeHandler

	base gen.ServerInterface
	app  *app.App
	once sync.Once
}

// WrapServer composes h onto base so GetMe and GetMyPermissions are served by h
// while every other operation delegates to base (defaulting to
// gen.Unimplemented{}).
func WrapServer(base gen.ServerInterface, h *MeHandler) gen.ServerInterface {
	s := newMeServer(base, h, nil)
	s.resolve()
	return s
}

func newMeServer(base gen.ServerInterface, h *MeHandler, a *app.App) *meServer {
	if prev, ok := base.(*meServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	return &meServer{handler: h, base: base, app: a}
}

func (s *meServer) resolve() {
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

func (s *meServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *meServer) GetMe(w http.ResponseWriter, r *http.Request) {
	s.handler.GetMe(w, r)
}

func (s *meServer) GetMyPermissions(w http.ResponseWriter, r *http.Request) {
	s.handler.GetMyPermissions(w, r)
}

// WireApp wires the Casbin Enforcer, PostgreSQL LISTEN/NOTIFY watcher, OpenAPI
// `x-authz` authorization middleware, and `GET /api/v1/me` +
// `GET /api/v1/me/permissions` handlers into hugo-cloud's API App from
// `cmd/hugo-cloud/wire.go` whenever `core.store` is registered.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}

	rawStore, ok := a.Repos.Lookup("core.store")
	if !ok {
		return
	}
	store, ok := rawStore.(*corestore.Store)
	if !ok || store == nil || store.DB() == nil {
		return
	}

	var (
		decisions     telemetry.Int64Counter
		authDecisions telemetry.Int64Counter
		mp            metric.MeterProvider
	)
	if a.Telemetry != nil {
		mp = a.Telemetry.MeterProvider
		if a.Telemetry.Instruments != nil {
			decisions = a.Telemetry.Instruments.AuthzDecisions
			authDecisions = a.Telemetry.Instruments.AuthDecisions
		}
	}

	pgDSN := ""
	if store.Dialect() == corestore.DialectPostgres {
		pgDSN = strings.TrimSpace(a.Config.DatabaseURL)
	}

	enf, err := New(Config{
		DB:                   store.DB(),
		PostgresDSN:          pgDSN,
		Logger:               a.Logger,
		DecisionsCounter:     decisions,
		AuthDecisionsCounter: authDecisions,
		MeterProvider:        mp,
		Clock:                a.Clock,
		LazyLoad:             true,
	})
	if err != nil {
		if a.Logger != nil {
			a.Logger.LogAttrs(context.Background(), slog.LevelError, "auth.auth_enforcer",
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "wire_enforcer_failed"),
			)
		}
		return
	}

	a.Enforcer = enf
	a.Repos.Register("authz.enforcer", enf)
	a.AddRoleRunner(app.RoleAPI, enf.RunWatcher)
	a.AddCloser(enf.Close)

	signingKey := resolveAppSessionSigningKey(context.Background(), a)
	var authn Authenticator
	jwtAuthn, err := NewJWTAuthenticator(JWTAuthenticatorConfig{
		SigningKey:     signingKey,
		Env:            a.Config.Env,
		ExpectedIssuer: a.Config.BaseURL,
		Store:          store,
		Clock:          a.Clock,
	})
	if err != nil {
		if a.Logger != nil {
			a.Logger.LogAttrs(context.Background(), slog.LevelError, "auth.auth_enforcer",
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "wire_authenticator_failed"),
			)
		}
		// Fail closed on every non-public route rather than leaving API routes unprotected.
		authn = AuthenticatorFunc(func(context.Context, *http.Request) (Principal, error) {
			return Principal{}, ErrUnauthenticated
		})
	} else {
		authn = jwtAuthn
	}

	var auditor AuditRecorder
	if appStore, appErr := approvals.OpenGORM(store.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); appErr == nil {
		auditor = NewAuditChainAdapter(appStore.AuditChain())
	}

	mw, err := NewMiddleware(MiddlewareConfig{
		Enforcer:      enf,
		Authenticator: authn,
		Spec:          a.PlannedSpec,
		AccountLookup: coreAccountLookup{accounts: store.Accounts()},
		Auditor:       auditor,
		Logger:        a.Logger,
		Clock:         a.Clock,
	})
	if err != nil {
		if a.Logger != nil {
			a.Logger.LogAttrs(context.Background(), slog.LevelError, "auth.auth_enforcer",
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "wire_middleware_failed"),
			)
		}
		return
	}

	handler := NewMeHandler(enf, a.Logger)
	handler.SetStore(store)
	srv := newMeServer(a.Server, handler, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
	a.APIMiddlewares = append(a.APIMiddlewares, mw.Handler)
}

func (h *MeHandler) lookupPlanDisplayName(ctx context.Context, planID string) string {
	pid := strings.ToLower(strings.TrimSpace(planID))
	if pid == "" {
		return ""
	}
	if h != nil && h.store != nil && h.store.DB() != nil && corestore.HasTable(h.store.DB(), "plans") {
		var row struct {
			Name string `gorm:"column:name"`
		}
		if err := h.store.DB().WithContext(ctx).Table("plans").Select("name").Where("id = ?", pid).Take(&row).Error; err == nil {
			if name := strings.TrimSpace(row.Name); name != "" {
				return name
			}
		}
	}
	if corestore.IsBlockedPlanID(pid) {
		return corestore.BlockedPlanName
	}
	return pid
}

func resolveAppSessionSigningKey(ctx context.Context, a *app.App) string {
	if a == nil || a.Secrets == nil {
		return ""
	}
	if val, err := a.Secrets.Get(ctx, "env:SESSION_SIGNING_KEY"); err == nil {
		trimmed := strings.TrimSpace(val)
		if trimmed != "" && trimmed != "__GENERATE_HEX32__" {
			if strings.HasPrefix(strings.ToLower(trimmed), string(ports.SecretSchemeGSM)+":") {
				if gsmVal, gsmErr := a.Secrets.Get(ctx, trimmed); gsmErr == nil && strings.TrimSpace(gsmVal) != "" {
					return strings.TrimSpace(gsmVal)
				}
			} else {
				return trimmed
			}
		}
	}
	for _, key := range []string{"SESSION_SIGNING_KEY", "hugo-session-signing-key"} {
		if id, ok := a.Config.SecretIDs[key]; ok && strings.TrimSpace(id) != "" {
			ref := strings.TrimSpace(id)
			if !strings.HasPrefix(strings.ToLower(ref), string(ports.SecretSchemeGSM)+":") {
				ref = string(ports.SecretSchemeGSM) + ":" + ref
			}
			if gsmVal, err := a.Secrets.Get(ctx, ref); err == nil && strings.TrimSpace(gsmVal) != "" {
				return strings.TrimSpace(gsmVal)
			}
		}
	}
	return ""
}

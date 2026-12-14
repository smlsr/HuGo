package jevrouting

import (
	"context"
	"errors"
	"net/http"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/billing/meter"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/jev"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	tiersstore "github.com/hugo-ai/hugo/internal/store/inferencetiers"
	jevstore "github.com/hugo-ai/hugo/internal/store/jevrouting"
	"github.com/hugo-ai/hugo/internal/store/platformadmin"
	"github.com/hugo-ai/hugo/pkg/ports"
)

type serverWrapper struct {
	gen.ServerInterface
	h *Handler
}

// WrapServer wraps base so all 16 CR-037 JEV Routing endpoints delegate to h.
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	if base == nil {
		base = gen.Unimplemented{}
	}
	return &serverWrapper{ServerInterface: base, h: h}
}

func (s *serverWrapper) GetPlatformJevConfig(w http.ResponseWriter, r *http.Request) {
	s.h.GetPlatformJevConfig(w, r)
}
func (s *serverWrapper) PutPlatformJevSettings(w http.ResponseWriter, r *http.Request, params gen.PutPlatformJevSettingsParams) {
	s.h.PutPlatformJevSettings(w, r, params)
}
func (s *serverWrapper) ListPlatformJevProfiles(w http.ResponseWriter, r *http.Request) {
	s.h.ListPlatformJevProfiles(w, r)
}
func (s *serverWrapper) CreatePlatformJevProfile(w http.ResponseWriter, r *http.Request, params gen.CreatePlatformJevProfileParams) {
	s.h.CreatePlatformJevProfile(w, r, params)
}
func (s *serverWrapper) UpdatePlatformJevProfile(w http.ResponseWriter, r *http.Request, profileId string, params gen.UpdatePlatformJevProfileParams) {
	s.h.UpdatePlatformJevProfile(w, r, profileId, params)
}
func (s *serverWrapper) DeletePlatformJevProfile(w http.ResponseWriter, r *http.Request, profileId string) {
	s.h.DeletePlatformJevProfile(w, r, profileId)
}
func (s *serverWrapper) GetTeamJevConfig(w http.ResponseWriter, r *http.Request) {
	s.h.GetTeamJevConfig(w, r)
}
func (s *serverWrapper) PutTeamJevPolicy(w http.ResponseWriter, r *http.Request, params gen.PutTeamJevPolicyParams) {
	s.h.PutTeamJevPolicy(w, r, params)
}
func (s *serverWrapper) CreateTeamJevProfile(w http.ResponseWriter, r *http.Request, params gen.CreateTeamJevProfileParams) {
	s.h.CreateTeamJevProfile(w, r, params)
}
func (s *serverWrapper) UpdateTeamJevProfile(w http.ResponseWriter, r *http.Request, profileId string, params gen.UpdateTeamJevProfileParams) {
	s.h.UpdateTeamJevProfile(w, r, profileId, params)
}
func (s *serverWrapper) DeleteTeamJevProfile(w http.ResponseWriter, r *http.Request, profileId string) {
	s.h.DeleteTeamJevProfile(w, r, profileId)
}
func (s *serverWrapper) GetMyJevRoutingConfig(w http.ResponseWriter, r *http.Request) {
	s.h.GetMyJevRoutingConfig(w, r)
}
func (s *serverWrapper) CreateMyJevProfile(w http.ResponseWriter, r *http.Request, params gen.CreateMyJevProfileParams) {
	s.h.CreateMyJevProfile(w, r, params)
}
func (s *serverWrapper) UpdateMyJevProfile(w http.ResponseWriter, r *http.Request, profileId string, params gen.UpdateMyJevProfileParams) {
	s.h.UpdateMyJevProfile(w, r, profileId, params)
}
func (s *serverWrapper) DeleteMyJevProfile(w http.ResponseWriter, r *http.Request, profileId string) {
	s.h.DeleteMyJevProfile(w, r, profileId)
}
func (s *serverWrapper) DecideJevModel(w http.ResponseWriter, r *http.Request, params gen.DecideJevModelParams) {
	s.h.DecideJevModel(w, r, params)
}

type dynamicAppAuthorizer struct {
	app *app.App
}

func (d *dynamicAppAuthorizer) Enforce(ctx context.Context, sub, dom, obj, act string) (bool, error) {
	if d == nil || d.app == nil {
		return false, errors.New("jevrouting: app unavailable")
	}
	enf := d.app.Enforcer
	if enf == nil && d.app.Repos != nil {
		if raw, ok := d.app.Repos.Lookup("authz.enforcer"); ok {
			enf, _ = raw.(app.Enforcer)
		}
	}
	if enf == nil {
		return false, errors.New("jevrouting: enforcer unavailable")
	}
	return enf.Enforce(ctx, sub, dom, obj, act)
}

// WireApp attaches CR-037 Platform, Team, User JEV routing profiles and
// runtime JEV decisioning + dip metering endpoints onto hugo-cloud.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}
	rawCore, ok := a.Repos.Lookup("core.store")
	if !ok {
		return
	}
	cs, ok := rawCore.(*corestore.Store)
	if !ok || cs == nil || cs.DB() == nil {
		return
	}

	jevDialect := jevstore.DialectPostgres
	tiersDialect := tiersstore.DialectPostgres
	billDialect := storebilling.DialectPostgres
	paDialect := platformadmin.DialectPostgres
	if cs.Dialect() == corestore.DialectSQLite {
		jevDialect = jevstore.DialectSQLite
		tiersDialect = tiersstore.DialectSQLite
		billDialect = storebilling.DialectSQLite
		paDialect = platformadmin.DialectSQLite
	}

	st, err := jevstore.New(jevDialect, cs.DB(), jevstore.WithClock(a.Clock))
	if err != nil {
		return
	}
	if jevDialect == jevstore.DialectSQLite {
		_ = st.EnsureSchema(context.Background())
	}

	var tiersSt *tiersstore.Store
	if rawTiers, ok := a.Repos.Lookup("inferencetiers.store"); ok {
		tiersSt, _ = rawTiers.(*tiersstore.Store)
	}
	if tiersSt == nil {
		if built, tErr := tiersstore.New(tiersDialect, cs.DB(), tiersstore.WithClock(a.Clock)); tErr == nil {
			if tiersDialect == tiersstore.DialectSQLite {
				_ = built.EnsureSchema(context.Background())
			}
			tiersSt = built
		}
	}

	var usageMeter ports.UsageMeter
	if rawMeter, ok := a.Repos.Lookup("billing.meter"); ok {
		usageMeter, _ = rawMeter.(ports.UsageMeter)
	}
	var prices ports.PriceCatalog
	if rawPrices, ok := a.Repos.Lookup("billing.price_catalog"); ok {
		prices, _ = rawPrices.(ports.PriceCatalog)
	}
	if prices == nil {
		if pc, ok := usageMeter.(ports.PriceCatalog); ok {
			prices = pc
		}
	}
	if usageMeter == nil {
		if bStore, bErr := storebilling.New(billDialect, cs.DB()); bErr == nil {
			if m, mErr := meter.New(bStore, meter.WithClock(a.Clock), meter.WithLogger(a.Logger)); mErr == nil {
				usageMeter = m
				if prices == nil {
					prices = m
				}
			}
		}
	}

	var auditor AuditAppender
	if rawAud, ok := a.Repos.Lookup("approvals.audit_chain"); ok {
		auditor, _ = rawAud.(AuditAppender)
	}
	if auditor == nil {
		if rawAud, ok := a.Repos.Lookup("audit.chain"); ok {
			auditor, _ = rawAud.(AuditAppender)
		}
	}
	if auditor == nil {
		if appStore, aErr := approvals.OpenGORM(cs.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); aErr == nil {
			auditor = appStore.AuditChain()
		}
	}

	var (
		paStore     *platformadmin.Store
		platformAud PlatformAuditAppender
	)
	if rawStore, ok := a.Repos.Lookup(platformadmin.RepoNameStore); ok {
		if existing, ok := rawStore.(*platformadmin.Store); ok && existing != nil {
			paStore = existing
			platformAud = existing.Audit()
		}
	}
	if platformAud == nil {
		if rawAud, ok := a.Repos.Lookup(platformadmin.RepoNameAdminAudit); ok {
			platformAud, _ = rawAud.(PlatformAuditAppender)
		}
	}
	if paStore == nil && platformAud == nil {
		if built, pErr := platformadmin.NewFromGORM(cs.DB(), paDialect, platformadmin.WithLogger(a.Logger), platformadmin.WithClock(a.Clock)); pErr == nil {
			paStore = built
			platformAud = built.Audit()
		}
	}

	engine, err := jev.New(jev.Config{
		Store:      st,
		TiersStore: tiersSt,
		Prices:     prices,
		Meter:      usageMeter,
		Clock:      a.Clock,
	})
	if err != nil {
		return
	}

	h, err := New(Config{
		Store:              st,
		Engine:             engine,
		Prices:             prices,
		Enforcer:           &dynamicAppAuthorizer{app: a},
		Auditor:            auditor,
		PlatformAdminStore: paStore,
		PlatformAuditor:    platformAud,
		IdempotencyRepo:    a.Repos.Idempotency,
		Clock:              a.Clock,
		Logger:             a.Logger,
	})
	if err != nil {
		return
	}

	a.Repos.Register(RepoKeyStore, st)
	a.Repos.Register(RepoKeyEngine, engine)
	if rawExec, ok := a.Repos.Lookup("runs.cloud_executor"); ok {
		if setter, ok := rawExec.(interface{ SetJevDecider(jev.Decider) }); ok {
			setter.SetJevDecider(engine)
		}
	}
	a.Server = WrapServer(a.Server, h)
}

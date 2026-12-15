package jevrouting

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strings"

	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/billing/meter"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/inference/upstream"
	"github.com/hugo-ai/hugo/internal/cloud/jev"
	"github.com/hugo-ai/hugo/internal/inference/selector"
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
		Classifier: wireBifrostClassifier(a, cs.DB(), billDialect),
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

type virtualKeyEnsurer interface {
	EnsureKey(ctx context.Context, accountID string) (string, error)
}

type virtualKeyRefresher interface {
	RefreshKey(ctx context.Context, accountID string) (string, error)
}

func wireBifrostClassifier(a *app.App, coreDB *gorm.DB, billDialect storebilling.Dialect) jev.ClassifierFunc {
	if a == nil {
		return nil
	}
	bifrostURL := strings.TrimSpace(a.Config.BifrostURL)
	if bifrostURL == "" {
		return nil
	}

	// Use a discard logger for the classifier's internal Bifrost client and
	// virtual-key manager so unconfigured, offline, or transient upstream errors
	// fall back cleanly to deterministic AnalyzePrompt with zero WARN/ERROR logs.
	silentLogger := slog.New(slog.DiscardHandler)
	adminSecrets := wrapClassifierSecrets(a.Secrets, a.Config)
	bfClient, err := upstream.NewBifrostClient(upstream.Config{
		BaseURL:     bifrostURL,
		VKHeader:    a.Config.BifrostVKHeader,
		AdminKeyRef: upstream.DefaultAdminKeySecretRef,
		Secrets:     adminSecrets,
		Clock:       a.Clock,
		Logger:      silentLogger,
		ServiceName: a.Config.ServiceName,
	})
	if err != nil {
		return nil
	}

	vkResolver, vkRefresher, staticVK := resolveClassifierVirtualKeys(a, adminSecrets, bfClient, coreDB, billDialect, silentLogger)
	envRouterModel, _ := lookupWireConfig(a, selector.EnvRouterModel)

	return NewBifrostClassifier(BifrostClassifierConfig{
		Upstream:            bfClient,
		VirtualKey:          staticVK,
		VirtualKeyResolver:  vkResolver,
		VirtualKeyRefresher: vkRefresher,
		EnvRouterModel:      envRouterModel,
		Timeout:             DefaultClassifierTimeout,
	})
}

const defaultBifrostAdminKeyGSMID = "hugo-bifrost-admin-key"

// classifierAdminSecrets wraps ports.Secrets so env:BIFROST_ADMIN_KEY falls
// back to Google Cloud Secret Manager refs (via HUGO_SECRET_IDS_JSON /
// app.Config.SecretIDs) in non-local cloud environments such as GKE, where
// hugo-cloud-api holds IAM secretAccessor on hugo-bifrost-admin-key rather than
// receiving a plaintext BIFROST_ADMIN_KEY env var.
type classifierAdminSecrets struct {
	base         ports.Secrets
	fallbackRefs []string
}

func wrapClassifierSecrets(base ports.Secrets, cfg app.Config) ports.Secrets {
	if base == nil {
		return nil
	}
	fallbacks := bifrostAdminKeyFallbackRefs(cfg)
	if len(fallbacks) == 0 {
		return base
	}
	return &classifierAdminSecrets{base: base, fallbackRefs: fallbacks}
}

func (s *classifierAdminSecrets) Get(ctx context.Context, name string) (string, error) {
	val, err := s.base.Get(ctx, name)
	if err == nil && strings.TrimSpace(val) != "" && !strings.HasPrefix(strings.TrimSpace(val), "__GENERATE") {
		return val, nil
	}
	if strings.TrimSpace(name) != upstream.DefaultAdminKeySecretRef {
		return val, err
	}
	for _, ref := range s.fallbackRefs {
		if fbVal, fbErr := s.base.Get(ctx, ref); fbErr == nil {
			trimmed := strings.TrimSpace(fbVal)
			if trimmed != "" && !strings.HasPrefix(trimmed, "__GENERATE") {
				return trimmed, nil
			}
		}
	}
	return val, err
}

func (s *classifierAdminSecrets) Put(ctx context.Context, name, value string) error {
	return s.base.Put(ctx, name, value)
}

func bifrostAdminKeyFallbackRefs(cfg app.Config) []string {
	envLower := strings.ToLower(strings.TrimSpace(cfg.Env))
	if envLower == "local" {
		return nil
	}
	var refs []string
	seen := make(map[string]struct{}, 4)
	addRef := func(ref string) {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			return
		}
		if _, dup := seen[ref]; dup {
			return
		}
		seen[ref] = struct{}{}
		refs = append(refs, ref)
	}

	sid := strings.TrimSpace(cfg.SecretIDs["BIFROST_ADMIN_KEY"])
	if sid == "" {
		sid = secretIDFromEnvJSON("BIFROST_ADMIN_KEY")
	}
	proj := strings.TrimSpace(cfg.GCPProject)
	if sid != "" {
		addRef("gsm:BIFROST_ADMIN_KEY")
		addRef("gsm:" + sid)
		if proj != "" {
			addRef("gsm:projects/" + proj + "/secrets/" + sid + "/versions/latest")
		}
		return refs
	}
	if proj != "" && envLower != "" && envLower != "test" {
		addRef("gsm:" + defaultBifrostAdminKeyGSMID)
		addRef("gsm:projects/" + proj + "/secrets/" + defaultBifrostAdminKeyGSMID + "/versions/latest")
	}
	return refs
}

func secretIDFromEnvJSON(key string) string {
	raw := strings.TrimSpace(os.Getenv("HUGO_SECRET_IDS_JSON"))
	if raw == "" {
		return ""
	}
	var m map[string]string
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return ""
	}
	if v := strings.TrimSpace(m[key]); v != "" {
		return v
	}
	for k, v := range m {
		if strings.EqualFold(strings.TrimSpace(k), key) && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func resolveClassifierVirtualKeys(
	a *app.App,
	adminSecrets ports.Secrets,
	bfClient *upstream.BifrostClient,
	coreDB *gorm.DB,
	billDialect storebilling.Dialect,
	silentLogger *slog.Logger,
) (VirtualKeyResolver, VirtualKeyResolver, string) {
	staticVK := ""
	for _, key := range []string{"INFERENCE_ROUTER_VK", "BIFROST_LOCAL_DEV_VK"} {
		if val, ok := lookupWireConfig(a, key); ok && strings.TrimSpace(val) != "" {
			staticVK = strings.TrimSpace(val)
			break
		}
	}

	if a != nil && a.Repos != nil {
		if raw, ok := a.Repos.Lookup("inference.router_vk_resolver"); ok && raw != nil {
			var ref VirtualKeyResolver
			if r, ok := raw.(virtualKeyRefresher); ok {
				ref = r.RefreshKey
			}
			switch v := raw.(type) {
			case VirtualKeyResolver:
				return v, ref, staticVK
			case selector.VirtualKeyResolver:
				return VirtualKeyResolver(v), ref, staticVK
			case func(context.Context, string) (string, error):
				return VirtualKeyResolver(v), ref, staticVK
			case virtualKeyEnsurer:
				return v.EnsureKey, ref, staticVK
			}
		}
	}

	if a == nil || bfClient == nil || adminSecrets == nil {
		return nil, nil, staticVK
	}

	var vkRepo ports.VirtualKeyRepo[storebilling.VirtualKey]
	if a.Repos != nil {
		if raw, ok := a.Repos.Lookup("billing.virtual_keys"); ok && raw != nil {
			if r, ok := raw.(ports.VirtualKeyRepo[storebilling.VirtualKey]); ok {
				vkRepo = r
			}
		}
	}
	if vkRepo == nil && coreDB != nil {
		if bStore, bErr := storebilling.New(
			billDialect,
			coreDB,
			storebilling.WithClock(a.Clock),
			storebilling.WithLogger(silentLogger),
			storebilling.WithServiceName(a.Config.ServiceName),
		); bErr == nil {
			vkRepo = bStore.VirtualKeys()
		}
	}
	if vkRepo == nil {
		return nil, nil, staticVK
	}

	wrapper, err := upstream.NewSecretKMSWrapper(adminSecrets, upstream.DefaultKMSKeySecretRef)
	if err != nil {
		return nil, nil, staticVK
	}
	envCipher, err := upstream.NewEnvelopeCipher(wrapper)
	if err != nil {
		return nil, nil, staticVK
	}
	vkMgr, err := upstream.NewVirtualKeyManager(upstream.VirtualKeyManagerConfig{
		Upstream:    bfClient,
		Repo:        vkRepo,
		Cipher:      envCipher,
		Clock:       a.Clock,
		Logger:      silentLogger,
		ServiceName: a.Config.ServiceName,
	})
	if err != nil {
		return nil, nil, staticVK
	}
	return vkMgr.EnsureKey, vkMgr.RefreshKey, staticVK
}

func lookupWireConfig(a *app.App, key string) (string, bool) {
	if a != nil && a.Secrets != nil {
		if val, err := a.Secrets.Get(context.Background(), "env:"+key); err == nil && strings.TrimSpace(val) != "" {
			return strings.TrimSpace(val), true
		}
		return "", false
	}
	val, ok := os.LookupEnv(key)
	if !ok {
		return "", false
	}
	return strings.TrimSpace(val), strings.TrimSpace(val) != ""
}

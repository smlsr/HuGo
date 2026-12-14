package selector

import (
	"context"
	"log/slog"
	"os"
	"strings"

	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/inference/upstream"
	"github.com/hugo-ai/hugo/internal/inference/stage"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/billing"
	"github.com/hugo-ai/hugo/internal/store/modelprofiles"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

// RepoKey is the app.Repos registration name for the wired modelselect.ModelSelector.
const RepoKey = "inference.model_selector"

// Lookup retrieves the wired modelselect.ModelSelector from repos.
func Lookup(repos *app.Repos) (modelselect.ModelSelector, bool) {
	if repos == nil {
		return nil, false
	}
	raw, ok := repos.Lookup(RepoKey)
	if !ok || raw == nil {
		return nil, false
	}
	sel, ok := raw.(modelselect.ModelSelector)
	return sel, ok
}

// WireApp constructs and registers the fast ModelSelector onto hugo-cloud's
// App container (from append-only cmd/hugo-cloud/wire.go) for roles that select
// inference models (api, worker) whenever modelprofiles repos are registered.
func WireApp(a *app.App) {
	if a == nil || a.Repos == nil {
		return
	}
	if a.Config.Role != app.RoleAPI && a.Config.Role != app.RoleWorker {
		return
	}

	profiles, ok := lookupProfileRepo(a.Repos)
	if !ok {
		logWireSkipped(a, "missing_profile_repo")
		return
	}
	policies, ok := lookupPolicyRepo(a.Repos)
	if !ok {
		logWireSkipped(a, "missing_policy_repo")
		return
	}
	receipts, ok := lookupReceiptRepo(a.Repos)
	if !ok {
		logWireSkipped(a, "missing_receipt_repo")
		return
	}

	envCfg, err := LoadEnvConfig(makeConfigLookup(a))
	if err != nil {
		logWireSkipped(a, "invalid_router_config")
		return
	}

	coreDB := lookupCoreDB(a)

	var cls *Classifier
	if bifrostURL := strings.TrimSpace(a.Config.BifrostURL); bifrostURL != "" {
		bfClient, bfErr := upstream.NewBifrostClient(upstream.Config{
			BaseURL:     bifrostURL,
			VKHeader:    a.Config.BifrostVKHeader,
			Secrets:     a.Secrets,
			Logger:      a.Logger,
			Clock:       a.Clock,
			ServiceName: a.Config.ServiceName,
		})
		if bfErr != nil {
			logWireSkipped(a, "invalid_bifrost_config")
			return
		}
		vkResolver, staticVK := resolveVirtualKeyResolver(a, bfClient, coreDB)
		cls, err = NewClassifier(ClassifierConfig{
			Upstream:           bfClient,
			Model:              envCfg.Model,
			Timeout:            envCfg.Timeout,
			VirtualKey:         staticVK,
			VirtualKeyResolver: vkResolver,
		})
		if err != nil {
			logWireSkipped(a, "classifier_init_failed")
			return
		}
	}

	stageStore, _ := stage.Lookup(a.Repos)
	auditRec := lookupAuditRecorder(a, coreDB)
	catalog := resolveCatalogProvider(a, coreDB)

	var (
		selectionsCounter    telemetry.Int64Counter
		selectorDuration     telemetry.Float64Histogram
		modelSelections      telemetry.Int64Counter
		modelRoutingDuration telemetry.Float64Histogram
		modelFallbacks       telemetry.Int64Counter
	)
	if a.Telemetry != nil && a.Telemetry.Instruments != nil {
		selectionsCounter = a.Telemetry.Instruments.InferenceSelections
		selectorDuration = a.Telemetry.Instruments.InferenceSelectorDuration
		modelSelections = a.Telemetry.Instruments.ModelSelections
		modelRoutingDuration = a.Telemetry.Instruments.ModelRoutingDuration
		modelFallbacks = a.Telemetry.Instruments.ModelFallbacks
	}

	svc, err := New(Config{
		Profiles:             profiles,
		Policies:             policies,
		Stage:                stageStore,
		Receipts:             receipts,
		Catalog:              catalog,
		Classifier:           cls,
		Audit:                auditRec,
		Clock:                a.Clock,
		SelectionsCounter:    selectionsCounter,
		SelectorDuration:     selectorDuration,
		ModelSelections:      modelSelections,
		ModelRoutingDuration: modelRoutingDuration,
		ModelFallbacks:       modelFallbacks,
		Logger:               a.Logger,
		ServiceName:          a.Config.ServiceName,
	})
	if err != nil {
		logWireSkipped(a, "selector_init_failed")
		return
	}

	a.Repos.Register(RepoKey, svc)
}

func lookupProfileRepo(repos *app.Repos) (modelselect.ModelProfileRepo, bool) {
	raw, ok := repos.Lookup(modelprofiles.RepoNameModelProfiles)
	if !ok || raw == nil {
		return nil, false
	}
	r, ok := raw.(modelselect.ModelProfileRepo)
	return r, ok
}

func lookupPolicyRepo(repos *app.Repos) (modelselect.AccountModelPolicyRepo, bool) {
	raw, ok := repos.Lookup(modelprofiles.RepoNameAccountModelPolicies)
	if !ok || raw == nil {
		return nil, false
	}
	r, ok := raw.(modelselect.AccountModelPolicyRepo)
	return r, ok
}

func lookupReceiptRepo(repos *app.Repos) (modelselect.SelectionReceiptRepo, bool) {
	raw, ok := repos.Lookup(modelprofiles.RepoNameSelectionReceipts)
	if !ok || raw == nil {
		return nil, false
	}
	r, ok := raw.(modelselect.SelectionReceiptRepo)
	return r, ok
}

type gormDBProvider interface {
	DB() *gorm.DB
}

func lookupCoreDB(a *app.App) *gorm.DB {
	if a == nil || a.Repos == nil {
		return nil
	}
	raw, ok := a.Repos.Lookup("core.store")
	if !ok || raw == nil {
		return nil
	}
	if p, ok := raw.(gormDBProvider); ok {
		return p.DB()
	}
	return nil
}

func lookupAuditRecorder(a *app.App, coreDB *gorm.DB) AuditRecorder {
	if a == nil || a.Repos == nil {
		return nil
	}
	clk := a.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	for _, key := range []string{"inference.selector.audit", "policy.audit_recorder", "approvals.audit_chain"} {
		raw, ok := a.Repos.Lookup(key)
		if !ok || raw == nil {
			continue
		}
		switch v := raw.(type) {
		case AuditRecorder:
			return v
		case *audit.Recorder:
			return NewAuditRecorder(v)
		case audit.Chain:
			return NewAuditRecorder(audit.New(v, audit.WithClock(clk)))
		}
	}
	if coreDB != nil {
		if appStore, err := approvals.OpenGORM(coreDB, approvals.WithLogger(a.Logger), approvals.WithClock(clk)); err == nil {
			return NewAuditRecorder(audit.New(appStore.AuditChain(), audit.WithClock(clk)))
		}
	}
	return nil
}

func resolveCatalogProvider(a *app.App, coreDB *gorm.DB) CatalogProvider {
	if a != nil && a.Repos != nil {
		if raw, ok := a.Repos.Lookup("inference.catalog_provider"); ok && raw != nil {
			if cp, ok := raw.(CatalogProvider); ok {
				return cp
			}
		}
	}
	if coreDB != nil {
		return NewPriceListCatalogProvider(coreDB, DefaultCloudCatalog()).WithClock(a.Clock)
	}
	return NewStaticCatalogProvider(DefaultCloudCatalog())
}

type virtualKeyEnsurer interface {
	EnsureKey(ctx context.Context, accountID string) (string, error)
}

func resolveVirtualKeyResolver(a *app.App, bfClient *upstream.BifrostClient, coreDB *gorm.DB) (VirtualKeyResolver, string) {
	staticVK := resolveRouterVirtualKey(a)
	if a == nil || a.Repos == nil {
		return nil, staticVK
	}

	for _, key := range []string{"inference.router_vk_resolver", "inference.virtual_key_manager", "billing.virtual_key_manager"} {
		raw, ok := a.Repos.Lookup(key)
		if !ok || raw == nil {
			continue
		}
		switch v := raw.(type) {
		case VirtualKeyResolver:
			return v, staticVK
		case func(context.Context, string) (string, error):
			return VirtualKeyResolver(v), staticVK
		case virtualKeyEnsurer:
			return v.EnsureKey, staticVK
		}
	}

	if bfClient == nil || a.Secrets == nil {
		return nil, staticVK
	}

	var vkRepo ports.VirtualKeyRepo[billing.VirtualKey]
	if raw, ok := a.Repos.Lookup("billing.virtual_keys"); ok && raw != nil {
		if r, ok := raw.(ports.VirtualKeyRepo[billing.VirtualKey]); ok {
			vkRepo = r
		}
	}
	if vkRepo == nil && coreDB != nil {
		if dialect, ok := billingDialectForGORM(coreDB); ok {
			if bStore, err := billing.New(
				dialect,
				coreDB,
				billing.WithClock(a.Clock),
				billing.WithLogger(a.Logger),
				billing.WithServiceName(a.Config.ServiceName),
			); err == nil {
				vkRepo = bStore.VirtualKeys()
			}
		}
	}
	if vkRepo == nil {
		return nil, staticVK
	}

	wrapper, err := upstream.NewSecretKMSWrapper(a.Secrets, upstream.DefaultKMSKeySecretRef)
	if err != nil {
		return nil, staticVK
	}
	envCipher, err := upstream.NewEnvelopeCipher(wrapper)
	if err != nil {
		return nil, staticVK
	}
	vkMgr, err := upstream.NewVirtualKeyManager(upstream.VirtualKeyManagerConfig{
		Upstream:    bfClient,
		Repo:        vkRepo,
		Cipher:      envCipher,
		Clock:       a.Clock,
		Logger:      a.Logger,
		ServiceName: a.Config.ServiceName,
	})
	if err != nil {
		return nil, staticVK
	}
	return vkMgr.EnsureKey, staticVK
}

func billingDialectForGORM(gdb *gorm.DB) (billing.Dialect, bool) {
	if gdb == nil || gdb.Dialector == nil {
		return "", false
	}
	switch strings.ToLower(gdb.Dialector.Name()) {
	case string(billing.DialectPostgres):
		return billing.DialectPostgres, true
	case string(billing.DialectSQLite), "sqlite3":
		return billing.DialectSQLite, true
	default:
		return "", false
	}
}

func resolveRouterVirtualKey(a *app.App) string {
	lookup := makeConfigLookup(a)
	for _, key := range []string{"INFERENCE_ROUTER_VK", "BIFROST_LOCAL_DEV_VK"} {
		if val, ok := lookup(key); ok && strings.TrimSpace(val) != "" {
			return strings.TrimSpace(val)
		}
	}
	return ""
}

func makeConfigLookup(a *app.App) func(string) (string, bool) {
	return func(key string) (string, bool) {
		if a != nil && a.Secrets != nil {
			if val, err := a.Secrets.Get(context.Background(), "env:"+key); err == nil && strings.TrimSpace(val) != "" {
				return val, true
			}
			return "", false
		}
		return os.LookupEnv(key)
	}
}

func logWireSkipped(a *app.App, outcome string) {
	if a == nil || a.Logger == nil {
		return
	}
	a.Logger.LogAttrs(context.Background(), slog.LevelWarn, LogEvent,
		slog.String("service", a.Config.ServiceName),
		slog.String("op", "wire"),
		slog.String("outcome", outcome),
	)
}

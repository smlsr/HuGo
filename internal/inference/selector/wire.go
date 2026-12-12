package selector

import (
	"context"
	"log/slog"
	"os"
	"strings"

	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/inference/upstream"
	"github.com/hugo-ai/hugo/internal/inference/stage"
	"github.com/hugo-ai/hugo/internal/policy/audit"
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
		routerVK := resolveRouterVirtualKey(a)
		cls, err = NewClassifier(ClassifierConfig{
			Upstream:   bfClient,
			Model:      envCfg.Model,
			Timeout:    envCfg.Timeout,
			VirtualKey: routerVK,
		})
		if err != nil {
			logWireSkipped(a, "classifier_init_failed")
			return
		}
	}

	stageStore, _ := stage.Lookup(a.Repos)
	auditRec := lookupAuditRecorder(a)

	var (
		selectionsCounter telemetry.Int64Counter
		selectorDuration  telemetry.Float64Histogram
	)
	if a.Telemetry != nil {
		selectionsCounter = a.Telemetry.Instruments.InferenceSelections
		selectorDuration = a.Telemetry.Instruments.InferenceSelectorDuration
	}

	svc, err := New(Config{
		Profiles:          profiles,
		Policies:          policies,
		Stage:             stageStore,
		Receipts:          receipts,
		Classifier:        cls,
		Audit:             auditRec,
		Clock:             a.Clock,
		SelectionsCounter: selectionsCounter,
		SelectorDuration:  selectorDuration,
		Logger:            a.Logger,
		ServiceName:       a.Config.ServiceName,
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

func lookupAuditRecorder(a *app.App) AuditRecorder {
	if a == nil || a.Repos == nil {
		return nil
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
			clk := a.Clock
			if clk == nil {
				clk = ports.RealClock{}
			}
			return NewAuditRecorder(audit.New(v, audit.WithClock(clk)))
		}
	}
	return nil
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

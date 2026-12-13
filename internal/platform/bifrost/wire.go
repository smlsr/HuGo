package bifrost

import (
	"log/slog"
	"os"
	"strings"

	"github.com/hugo-ai/hugo/internal/cloud/app"
	platformsvc "github.com/hugo-ai/hugo/internal/platform"
	"github.com/hugo-ai/hugo/internal/store/platformadmin"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// RepoKeyPlatformBifrostService is the hugo-cloud App.Repos key storing the
// wired *bifrost.Service instance.
const RepoKeyPlatformBifrostService = "platform.bifrost_service"

const repoKeyPlatformAdminService = "platform.admin_service"

// Option customizes a *Service constructed via NewFromApp.
type Option func(*ServiceConfig)

// WithMirrorAudit wires an optional PlatformAdminAudit mirror callback
// (mirroring Bifrost control-plane audit rows into audit_events atomically).
func WithMirrorAudit(fn platformsvc.MirrorAuditFunc) Option {
	return func(cfg *ServiceConfig) {
		cfg.MirrorAudit = fn
	}
}

// NewFromApp builds a *Service configured from a's runtime config and environment.
func NewFromApp(a *app.App, psvc *platformsvc.Service, opts ...Option) (*Service, error) {
	if psvc == nil {
		return nil, ErrUnavailable
	}

	env := strings.ToLower(strings.TrimSpace(os.Getenv("HUGO_ENV")))
	if env == "" && a != nil {
		env = strings.ToLower(strings.TrimSpace(a.Config.Env))
	}
	if env == "" {
		env = "local"
	}
	localish := env == "local" || env == "test"

	fakesURL := strings.TrimSpace(os.Getenv("HUGO_FAKES_URL"))
	bifrostBaseURL := strings.TrimRight(strings.TrimSpace(os.Getenv("BIFROST_BASE_URL")), "/")
	if bifrostBaseURL == "" && a != nil {
		bifrostBaseURL = strings.TrimRight(strings.TrimSpace(a.Config.BifrostURL), "/")
	}
	healthzURL := strings.TrimSpace(os.Getenv("BIFROST_HEALTHZ_URL"))
	if healthzURL == "" && bifrostBaseURL != "" {
		healthzURL = bifrostBaseURL + "/healthz"
	}

	var clk ports.Clock
	var logger *slog.Logger
	if a != nil {
		clk = a.Clock
		logger = a.Logger
	}

	supervisor := NewHTTPSupervisor(SupervisorConfig{
		ConfigFilePath:        strings.TrimSpace(os.Getenv("BIFROST_CONFIG_PATH")),
		PIDFilePath:           strings.TrimSpace(os.Getenv("BIFROST_PID_FILE")),
		ReloadURL:             strings.TrimSpace(os.Getenv("BIFROST_RELOAD_URL")),
		RestartURL:            strings.TrimSpace(os.Getenv("BIFROST_RESTART_URL")),
		HealthzURL:            healthzURL,
		OfflineDefaultHealthy: localish,
		AllowNoopRestart:      localish,
		Clock:                 clk,
	})

	vertex := NewDefaultVertexVerifier(DefaultVertexVerifierConfig{
		Env:             env,
		FakesBaseURL:    fakesURL,
		ProvisionScript: strings.TrimSpace(os.Getenv("HUGO_VERTEX_PROVISION_SCRIPT")),
	})

	prober := &DefaultProviderProber{
		Vertex:     vertex,
		BifrostURL: bifrostBaseURL,
		Clock:      clk,
	}

	var regions []string
	if rawRegions := strings.TrimSpace(os.Getenv("VERTEX_REGIONS")); rawRegions != "" {
		for _, r := range strings.Split(rawRegions, ",") {
			if tr := strings.TrimSpace(r); tr != "" {
				regions = append(regions, tr)
			}
		}
	}

	svcCfg := ServiceConfig{
		PlatformService:        psvc,
		Supervisor:             supervisor,
		VertexVerifier:         vertex,
		ProviderProber:         prober,
		DefaultBackendMode:     strings.TrimSpace(os.Getenv("GOOGLE_GEMINI_BACKEND_MODE")),
		DefaultVertexProjectID: strings.TrimSpace(os.Getenv("VERTEX_PROJECT_ID")),
		DefaultVertexRegion:    strings.TrimSpace(os.Getenv("VERTEX_REGION")),
		DefaultVertexRegions:   regions,
		DefaultReloadMode:      strings.TrimSpace(os.Getenv("BIFROST_CONFIG_RELOAD_MODE")),
		Clock:                  clk,
		Logger:                 logger,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&svcCfg)
		}
	}
	return NewService(svcCfg)
}

// WireCloud constructs and registers *bifrost.Service on hugo-cloud's App
// composition root (cmd/hugo-cloud/wire.go).
func WireCloud(a *app.App) {
	if a == nil || a.Repos == nil {
		return
	}
	if _, exists := a.Repos.Lookup(RepoKeyPlatformBifrostService); exists {
		return
	}

	var psvc *platformsvc.Service
	if raw, ok := a.Repos.Lookup(repoKeyPlatformAdminService); ok {
		if existing, ok := raw.(*platformsvc.Service); ok && existing != nil {
			psvc = existing
		}
	}
	if psvc == nil {
		if raw, ok := a.Repos.Lookup(platformadmin.RepoNameStore); ok {
			if st, ok := raw.(*platformadmin.Store); ok && st != nil {
				if built, err := platformsvc.NewService(platformsvc.Config{
					Store:  st,
					Clock:  a.Clock,
					Logger: a.Logger,
				}); err == nil {
					psvc = built
				}
			}
		}
	}
	if psvc == nil {
		return
	}

	svc, err := NewFromApp(a, psvc)
	if err != nil {
		if a.Logger != nil {
			a.Logger.Error("platform.bifrost.wire_failed", "error", err.Error())
		}
		return
	}
	a.Repos.Register(RepoKeyPlatformBifrostService, svc)
}

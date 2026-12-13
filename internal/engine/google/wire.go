package google

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"strings"
	"sync"

	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// FactoryOption customizes drivers built by Factory / Register.
type FactoryOption func(*factoryOpts)

type factoryOpts struct {
	httpClient     *http.Client
	logger         *slog.Logger
	vertexVerifier func(ctx context.Context, projectID, region string) error
	models         []ports.ModelInfo
}

// WithFactoryHTTPClient overrides the HTTP client used by drivers created via Factory.
func WithFactoryHTTPClient(c *http.Client) FactoryOption {
	return func(o *factoryOpts) { o.httpClient = c }
}

// WithFactoryLogger attaches an slog.Logger to drivers created via Factory.
func WithFactoryLogger(l *slog.Logger) FactoryOption {
	return func(o *factoryOpts) { o.logger = l }
}

// WithFactoryVertexVerifier attaches a Vertex AI enablement/IAM readiness check
// executed during startup in `google_vertex` mode.
func WithFactoryVertexVerifier(fn func(ctx context.Context, projectID, region string) error) FactoryOption {
	return func(o *factoryOpts) { o.vertexVerifier = fn }
}

// WithFactoryModels supplies static model metadata for offline / local tests.
func WithFactoryModels(models []ports.ModelInfo) FactoryOption {
	return func(o *factoryOpts) {
		if len(models) > 0 {
			o.models = append([]ports.ModelInfo(nil), models...)
		}
	}
}

// DefaultEngineConfig returns the canonical ENG-CATALOG EngineConfig for Google
// Gemini supporting explicit `google_vertex` (ADC, zero static API key) and
// `google_ai_studio` (GEMINI_API_KEY secret ref) modes.
func DefaultEngineConfig(settings map[string]string) registry.EngineConfig {
	merged := make(map[string]string, len(settings)+4)
	if len(settings) > 0 {
		maps.Copy(merged, settings)
	}

	mode := strings.ToLower(strings.TrimSpace(merged["google_backend_mode"]))
	if mode == "" {
		mode = strings.ToLower(strings.TrimSpace(os.Getenv(BackendModeEnvVar)))
	}
	if mode != BackendModeAIStudio {
		mode = BackendModeVertex
	}
	merged["google_backend_mode"] = mode

	if mode == BackendModeVertex {
		projectID := firstNonEmptyStr(merged["vertex_project_id"], os.Getenv(VertexProjectEnvVar), os.Getenv("GOOGLE_CLOUD_PROJECT"), DefaultVertexProjectID)
		region := firstNonEmptyStr(merged["vertex_region"], os.Getenv(VertexRegionEnvVar), os.Getenv("GOOGLE_CLOUD_LOCATION"), DefaultVertexRegion)
		merged["vertex_project_id"] = projectID
		merged["vertex_region"] = region
		if strings.TrimSpace(merged["base_url"]) == "" {
			if raw := strings.TrimSpace(os.Getenv("VERTEX_BASE_URL")); raw != "" {
				merged["base_url"] = raw
			} else if fakes := strings.TrimRight(strings.TrimSpace(os.Getenv("HUGO_FAKES_URL")), "/"); fakes != "" {
				merged["base_url"] = fakes + "/fake/vertex/"
			}
		}

		return registry.EngineConfig{
			ID:          DriverID,
			DriverName:  DriverID,
			DisplayName: DisplayName,
			Kind:        ports.KindAPI,
			AuthFields: []ports.EngineAuthField{
				{
					Name:        "google_backend_mode",
					Label:       "Gemini Backend Mode",
					Secret:      false,
					Required:    false,
					EnvVar:      BackendModeEnvVar,
					Description: "google_vertex (ADC, no static API key required) or google_ai_studio (GEMINI_API_KEY).",
				},
				{
					Name:        "vertex_project_id",
					Label:       "Vertex Project ID",
					Secret:      false,
					Required:    false,
					EnvVar:      VertexProjectEnvVar,
					Description: "GCP project ID for Vertex AI (default hugo-517401).",
				},
				{
					Name:        "vertex_region",
					Label:       "Vertex Region",
					Secret:      false,
					Required:    false,
					EnvVar:      VertexRegionEnvVar,
					Description: "GCP region for Vertex AI (default us-central1).",
				},
			},
			Settings: merged,
		}
	}

	return registry.EngineConfig{
		ID:          DriverID,
		DriverName:  DriverID,
		DisplayName: DisplayName,
		Kind:        ports.KindAPI,
		AuthFields: []ports.EngineAuthField{
			{
				Name:        "api_key",
				Label:       "Gemini API Key",
				Secret:      true,
				Required:    true,
				EnvVar:      GeminiAPIKeyEnvVar,
				Description: "API key from Google AI Studio for direct Gemini API access.",
			},
		},
		SecretRefs: map[string]string{
			"api_key": DefaultAPIKeyRef,
		},
		Settings: merged,
	}
}

// Factory builds an ENG-CATALOG registry.DriverFactory for the "google" driver.
func Factory(opts ...FactoryOption) registry.DriverFactory {
	var fo factoryOpts
	for _, opt := range opts {
		if opt != nil {
			opt(&fo)
		}
	}
	return func(ctx context.Context, cfg registry.EngineConfig, resolvedSecrets map[string]string) (ports.Driver, error) {
		var mode, projectID, region, baseURL string
		if cfg.Settings != nil {
			mode = strings.TrimSpace(cfg.Settings["google_backend_mode"])
			projectID = strings.TrimSpace(cfg.Settings["vertex_project_id"])
			region = strings.TrimSpace(cfg.Settings["vertex_region"])
			baseURL = strings.TrimSpace(cfg.Settings["base_url"])
		}
		apiKey := strings.TrimSpace(resolvedSecrets["api_key"])
		return New(ctx, Config{
			BackendMode:     mode,
			VertexProjectID: projectID,
			VertexRegion:    region,
			VertexVerifier:  fo.vertexVerifier,
			APIKey:          apiKey,
			BaseURL:         baseURL,
			HTTPClient:      fo.httpClient,
			Logger:          fo.logger,
			Models:          fo.models,
		})
	}
}

// Register registers the "google" driver factory with an ENG-CATALOG Registry.
func Register(reg *registry.Registry, opts ...FactoryOption) error {
	if reg == nil {
		return fmt.Errorf("google: registry is required")
	}
	return reg.RegisterFactory(DriverID, Factory(opts...))
}

var (
	appRegMu sync.RWMutex
	appRegs  = make(map[*app.App]*registry.Registry)
)

// Wire registers the Google Gemini engine driver and explicit backend configuration
// (`google_vertex` ADC default or `google_ai_studio` GEMINI_API_KEY) on hugod's
// application lifecycle (`cmd/hugod/wire.go`).
func Wire(a *app.App) error {
	if a == nil {
		return fmt.Errorf("google: app is nil")
	}

	env := strings.ToLower(strings.TrimSpace(a.Config.Env))
	if env == "" {
		env = strings.ToLower(strings.TrimSpace(os.Getenv("HUGO_ENV")))
	}
	if env == "" {
		env = "local"
	}

	settings := map[string]string{}
	if env == "local" || env == "test" {
		if strings.TrimSpace(os.Getenv("VERTEX_BASE_URL")) == "" && strings.TrimSpace(os.Getenv("HUGO_FAKES_URL")) == "" {
			// Ensure local/offline hugod startup in google_vertex mode does not require live GCP metadata
			// or a static GEMINI_API_KEY.
			settings["base_url"] = "http://127.0.0.1:19999/fake/vertex/"
		}
	}

	reg := registry.New(
		registry.WithSecrets(a.Secrets),
		registry.WithClock(a.Clock),
		registry.WithLogger(a.Logger),
		registry.WithFactory(DriverID, Factory(WithFactoryLogger(a.Logger))),
	)
	if err := reg.LoadConfigs(context.Background(), []registry.EngineConfig{DefaultEngineConfig(settings)}); err != nil {
		return fmt.Errorf("google: load engine config: %w", err)
	}

	appRegMu.Lock()
	appRegs[a] = reg
	appRegMu.Unlock()

	a.AddCloseHook(func(context.Context) error {
		appRegMu.Lock()
		delete(appRegs, a)
		appRegMu.Unlock()
		return nil
	})
	return nil
}

// RegistryFromApp returns the ENG-CATALOG Google Gemini registry wired onto a by Wire, or nil.
func RegistryFromApp(a *app.App) *registry.Registry {
	appRegMu.RLock()
	defer appRegMu.RUnlock()
	return appRegs[a]
}

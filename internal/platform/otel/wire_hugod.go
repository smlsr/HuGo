package otel

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"

	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// CommandReloadOtel is the command type for bot-side OTel collector reloads.
	CommandReloadOtel = "platform.otel.reload"
	// CommandRestartOtel is the command type for bot-side OTel collector restarts.
	CommandRestartOtel = "platform.otel.restart"
)

var (
	hugodMu          sync.RWMutex
	hugodSupervisors = map[*botapp.App]*Service{}
)

// WireHugod attaches the Platform OTel Collector supervisor to a hugod App
// lifecycle, registers bot-side reload/restart command appliers when an
// Appliers registry is present, and cleans up the handle when the App closes.
func WireHugod(a *botapp.App) error {
	if a == nil {
		return fmt.Errorf("platform otel: hugod app is nil")
	}

	svc := NewService(Config{
		ConfigPath:          strings.TrimSpace(os.Getenv("OTEL_RUNTIME_CONFIG_PATH")),
		PIDFile:             strings.TrimSpace(os.Getenv("OTEL_PID_FILE")),
		HealthzURL:          strings.TrimSpace(os.Getenv("OTEL_HEALTHZ_URL")),
		ReloadMode:          strings.TrimSpace(os.Getenv("OTEL_CONFIG_RELOAD_MODE")),
		DefaultProjectID:    strings.TrimSpace(os.Getenv("OTEL_GCP_PROJECT_ID")),
		DefaultExporterMode: defaultExporterModeFromEnv(),
		Clock:               a.Clock,
		Logger:              a.Logger,
	})

	hugodMu.Lock()
	hugodSupervisors[a] = svc
	hugodMu.Unlock()

	a.AddCloseHook(func(_ context.Context) error {
		hugodMu.Lock()
		delete(hugodSupervisors, a)
		hugodMu.Unlock()
		return nil
	})

	if a.Appliers != nil {
		_ = a.Appliers.Register(CommandReloadOtel, func(ctx context.Context, _ ports.Command) (ports.CommandResult, error) {
			if _, err := svc.Reload(ctx, "hugod:applier", "command-driven collector reload"); err != nil {
				return ports.CommandResult{}, err
			}
			return ports.CommandResult{}, nil
		})
		_ = a.Appliers.Register(CommandRestartOtel, func(ctx context.Context, _ ports.Command) (ports.CommandResult, error) {
			if _, err := svc.Restart(ctx, "hugod:applier", "command-driven collector restart"); err != nil {
				return ports.CommandResult{}, err
			}
			return ports.CommandResult{}, nil
		})
	}
	return nil
}

// ForHugodApp returns the Platform OTel supervisor wired onto a, or nil if
// WireHugod has not been called for a.
func ForHugodApp(a *botapp.App) *Service {
	if a == nil {
		return nil
	}
	hugodMu.RLock()
	defer hugodMu.RUnlock()
	return hugodSupervisors[a]
}

func defaultExporterModeFromEnv() string {
	env := strings.ToLower(strings.TrimSpace(os.Getenv("HUGO_ENV")))
	if env == "local" || env == "test" {
		return ExporterModeFile
	}
	return ExporterModeGoogleCloud
}

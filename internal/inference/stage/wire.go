package stage

import (
	"context"
	"log/slog"
	"os"
	"strings"

	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

// RepoKey is the app.Repos registration name for the Redis StagedPromptStore.
const RepoKey = "inference.staged_prompt_store"

// Lookup retrieves the wired modelselect.StagedPromptStore from repos.
func Lookup(repos *app.Repos) (modelselect.StagedPromptStore, bool) {
	if repos == nil {
		return nil, false
	}
	raw, ok := repos.Lookup(RepoKey)
	if !ok || raw == nil {
		return nil, false
	}
	s, ok := raw.(modelselect.StagedPromptStore)
	return s, ok
}

// WireApp constructs and registers the Redis KMS-encrypted StagedPromptStore
// onto hugo-cloud's App container (from append-only cmd/hugo-cloud/wire.go)
// for roles that stage or consume inference prompts (api, worker) whenever
// RedisURL is configured.
func WireApp(a *app.App) {
	if a == nil {
		return
	}
	if a.Config.Role != app.RoleAPI && a.Config.Role != app.RoleWorker {
		return
	}
	redisURL := strings.TrimSpace(a.Config.RedisURL)
	if redisURL == "" {
		return
	}

	envCfg, err := LoadEnvConfig(makeConfigLookup(a))
	if err != nil {
		logWireSkipped(a, "invalid_stage_config")
		return
	}

	client, err := NewRESPClient(RESPClientConfig{
		URL:       redisURL,
		TLSCAFile: a.Config.RedisTLSCAFile,
		TLSCAPEM:  a.Config.RedisTLSCAPEM,
	})
	if err != nil {
		logWireSkipped(a, "invalid_redis_config")
		return
	}

	wrapper, err := NewSecretKMSWrapper(a.Secrets, DefaultKMSKeySecretRef)
	if err != nil {
		_ = client.Close()
		logWireSkipped(a, "missing_secrets_store")
		return
	}
	cipher, err := NewEnvelopeCipher(wrapper)
	if err != nil {
		_ = client.Close()
		logWireSkipped(a, "cipher_init_failed")
		return
	}

	var stageOps telemetry.Int64Counter
	if a.Telemetry != nil {
		stageOps = a.Telemetry.Instruments.InferenceStageOps
	}

	store, err := New(Config{
		Backend:     client,
		Cipher:      cipher,
		Clock:       a.Clock,
		DefaultTTL:  envCfg.DefaultTTL,
		MaxBytes:    envCfg.MaxBytes,
		StageOps:    stageOps,
		Logger:      a.Logger,
		ServiceName: a.Config.ServiceName,
	})
	if err != nil {
		_ = client.Close()
		logWireSkipped(a, "store_init_failed")
		return
	}

	if a.Repos != nil {
		a.Repos.Register(RepoKey, store)
	}
	a.AddCloser(func(context.Context) error { return client.Close() })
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
	a.Logger.LogAttrs(context.Background(), slog.LevelWarn, "infer.cap_mdl_stage",
		slog.String("service", a.Config.ServiceName),
		slog.String("op", "wire"),
		slog.String("outcome", outcome),
	)
}

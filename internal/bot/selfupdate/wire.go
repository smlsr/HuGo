package selfupdate

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"path/filepath"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

// Wire attaches the hugod self-update coordinator to hugod's App composition
// root (registered in cmd/hugod/wire.go).
//
// When HUGO_SELFUPDATE_URL (or HUGO_SELFUPDATE_ENABLED=true with
// HUGO_API_BASE_URL) is configured in a.Secrets, Wire starts the background
// policy poller and registers a shutdown hook on a.AddCloseHook so the poller
// stops cleanly before App.Close returns.
func Wire(a *app.App) error {
	if a == nil {
		return nil
	}

	ctx := context.Background()
	policyBaseURL := secretEnvValue(ctx, a.Secrets, "HUGO_SELFUPDATE_URL")
	enabledRaw := secretEnvValue(ctx, a.Secrets, "HUGO_SELFUPDATE_ENABLED")
	if policyBaseURL == "" && isTruthy(enabledRaw) {
		policyBaseURL = secretEnvValue(ctx, a.Secrets, "HUGO_API_BASE_URL")
	}
	if policyBaseURL == "" {
		return nil
	}

	pollInterval := DefaultPollInterval
	if rawInterval := secretEnvValue(ctx, a.Secrets, "HUGO_SELFUPDATE_POLL_INTERVAL"); rawInterval != "" {
		if d, err := time.ParseDuration(rawInterval); err == nil && d > 0 {
			pollInterval = d
		}
	}

	stagingDir := ""
	if strings.TrimSpace(a.Config.DataDir) != "" {
		stagingDir = filepath.Join(a.Config.DataDir, "updates")
	}

	allowLoopback := isLocalOrTestEnv(a.Config.Env)
	var verifier SignatureVerifier
	if rawPub := secretEnvValue(ctx, a.Secrets, "HUGO_SELFUPDATE_PUBKEY"); rawPub != "" {
		if pub, ok := decodePublicKey(rawPub); ok {
			keyID := secretEnvValue(ctx, a.Secrets, "HUGO_SELFUPDATE_KEY_ID")
			if keyID == "" {
				keyID = "default"
			}
			verifier = Ed25519Verifier{Keys: map[string]ed25519.PublicKey{keyID: pub}}
		}
	}

	coord := New(Config{
		Platform:          prodcap.PlatformHugod,
		StagingDir:        stagingDir,
		PollInterval:      pollInterval,
		AllowLoopbackHTTP: allowLoopback,
		PolicyFetcher:     &HTTPPolicyFetcher{BaseURL: policyBaseURL},
		ArtifactFetcher:   &HTTPArtifactFetcher{AllowLoopbackHTTP: allowLoopback},
		Verifier:          verifier,
		Bus:               a.Bus,
		Clock:             a.Clock,
		Logger:            a.Logger,
		Telemetry:         a.Telemetry,
	})

	runCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = coord.Run(runCtx)
	}()

	a.AddCloseHook(func(closeCtx context.Context) error {
		cancel()
		select {
		case <-done:
			return nil
		case <-closeCtx.Done():
			return closeCtx.Err()
		}
	})
	return nil
}

func secretEnvValue(ctx context.Context, secrets ports.Secrets, key string) string {
	if secrets == nil || strings.TrimSpace(key) == "" {
		return ""
	}
	v, err := secrets.Get(ctx, string(ports.SecretSchemeEnv)+":"+key)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(v)
}

func isTruthy(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func isLocalOrTestEnv(env string) bool {
	switch strings.ToLower(strings.TrimSpace(env)) {
	case "", "local", "dev", "ci", "test":
		return true
	default:
		return false
	}
}

func decodePublicKey(raw string) (ed25519.PublicKey, bool) {
	s := strings.TrimSpace(raw)
	for _, dec := range []func(string) ([]byte, error){
		base64.StdEncoding.DecodeString,
		base64.RawStdEncoding.DecodeString,
		hex.DecodeString,
	} {
		if b, err := dec(s); err == nil && len(b) == ed25519.PublicKeySize {
			return ed25519.PublicKey(b), true
		}
	}
	return nil, false
}

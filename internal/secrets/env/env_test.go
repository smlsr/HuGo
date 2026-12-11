package env_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/hugo-ai/hugo/internal/secrets/env"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/conformance"
)

func TestAC3_EnvConformanceSuite(t *testing.T) {
	conformance.RunSecretsSuite(t, func(t *testing.T) ports.Secrets {
		t.Helper()
		return env.NewMap(nil)
	})
}

func TestEnvPrecedenceDotenvParsingAndFallback(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	envPath := filepath.Join(tmpDir, "local.env")

	content := strings.Join([]string{
		"# Comment line",
		"DATABASE_URL=postgres://hugo:hugo@postgres:5432/hugo?sslmode=disable",
		"export SESSION_SIGNING_KEY=MC4CAQAwBQYDK2VwBCIEIExampleKey==",
		`BIFROST_ADMIN_KEY="quoted-with-\"escape\"-and-hash-#1"`,
		`RSA_JWK='{"kty":"RSA","alg":"RS256","kid":"k1"}'`,
		"INLINE_COMMENT_KEY=plain-value # trailing comment",
		"HEALTH_PUBLIC_DETAIL=true",
		"UNREPLACED_PLACEHOLDER=__GENERATE_HEX32__",
		"EMPTY_KEY=",
	}, "\n") + "\n"

	if err := os.WriteFile(envPath, []byte(content), 0o600); err != nil {
		t.Fatalf("write temp env file: %v", err)
	}

	procEnv := map[string]string{
		"DATABASE_URL": "postgres://override@127.0.0.1:5432/hugo",
		"ONLY_IN_PROC": "proc-secret-value",
		"EMPTY_IN_ENV": "",
	}

	store, err := env.NewFromFile(envPath,
		env.WithLookupFunc(func(k string) (string, bool) {
			v, ok := procEnv[k]
			return v, ok
		}),
		env.WithFallbackSchemes(ports.SecretSchemeGSM),
	)
	if err != nil {
		t.Fatalf("NewFromFile: %v", err)
	}

	// Process env overrides dotenv file value (CONFIG-KEYS.md precedence).
	got, err := store.Get(ctx, "env:DATABASE_URL")
	if err != nil || got != procEnv["DATABASE_URL"] {
		t.Fatalf("process env override: got=(%q, %v), want %q", got, err, procEnv["DATABASE_URL"])
	}

	// Put overrides process env without mutating process env.
	if err := store.Put(ctx, "env:DATABASE_URL", "postgres://put-override@localhost/hugo"); err != nil {
		t.Fatalf("Put override: %v", err)
	}
	got, err = store.Get(ctx, "env:DATABASE_URL")
	if err != nil || got != "postgres://put-override@localhost/hugo" {
		t.Fatalf("Put override Get: got=(%q, %v)", got, err)
	}

	// Exported, quoted, single-quoted JSON, and inline-comment values parse cleanly.
	cases := map[string]string{
		"env:SESSION_SIGNING_KEY":  "MC4CAQAwBQYDK2VwBCIEIExampleKey==",
		"gsm:SESSION_SIGNING_KEY":  "MC4CAQAwBQYDK2VwBCIEIExampleKey==", // via WithFallbackSchemes
		"env:BIFROST_ADMIN_KEY":    `quoted-with-"escape"-and-hash-#1`,
		"env:RSA_JWK":              `{"kty":"RSA","alg":"RS256","kid":"k1"}`,
		"env:INLINE_COMMENT_KEY":   "plain-value",
		"env:ONLY_IN_PROC":         "proc-secret-value",
		"env:health.public_detail": "true", // D-006 dotted -> UPPER_SNAKE_CASE fallback
	}
	for ref, want := range cases {
		got, err := store.Get(ctx, ref)
		if err != nil || got != want {
			t.Fatalf("Get(%q): got=(%q, %v), want (%q, nil)", ref, got, err, want)
		}
	}

	// Empty keys and unreplaced placeholders return ErrNotFound.
	for _, missing := range []string{
		"env:EMPTY_KEY",
		"env:EMPTY_IN_ENV",
		"env:UNREPLACED_PLACEHOLDER",
		"env:DOES_NOT_EXIST",
	} {
		if _, err := store.Get(ctx, missing); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("Get(%q): want ErrNotFound, got %v", missing, err)
		}
	}

	// StrictScheme rejects non-env refs.
	strict := env.NewMap(map[string]string{"SESSION_SIGNING_KEY": "abc"}, env.WithStrictScheme(true))
	if _, err := strict.Get(ctx, "gsm:SESSION_SIGNING_KEY"); !errors.Is(err, ports.ErrInvalidSecretRef) {
		t.Fatalf("StrictScheme Get gsm: want ErrInvalidSecretRef, got %v", err)
	}
	const secretVal = "never-leak-env-secret-123"
	if err := strict.Put(ctx, "gsm:SESSION_SIGNING_KEY", secretVal); !errors.Is(err, ports.ErrInvalidSecretRef) {
		t.Fatalf("StrictScheme Put gsm: want ErrInvalidSecretRef, got %v", err)
	} else if strings.Contains(err.Error(), secretVal) {
		t.Fatalf("error leaked secret value")
	}

	// Parse repo's actual config/local.env.example cleanly.
	examplePath := filepath.Join("..", "..", "..", "config", "local.env.example")
	parsedExample, err := env.ParseEnvFile(examplePath)
	if err != nil {
		t.Fatalf("ParseEnvFile(config/local.env.example): %v", err)
	}
	if parsedExample["HUGO_ENV"] != "local" {
		t.Fatalf("expected HUGO_ENV=local in example, got %q", parsedExample["HUGO_ENV"])
	}
	if _, exists := parsedExample["KMS_KEY_DATA"]; exists {
		t.Fatalf("unreplaced __GENERATE_HEX32__ placeholder for KMS_KEY_DATA must not be returned as a valid secret")
	}
}

func TestEnvConcurrencyAndContextCancellation(t *testing.T) {
	store := env.NewMap(map[string]string{"SHARED": "init"})
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := store.Get(cancelCtx, "env:SHARED"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled Get: want context.Canceled, got %v", err)
	}
	if err := store.Put(cancelCtx, "env:SHARED", "v"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled Put: want context.Canceled, got %v", err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			ctx := context.Background()
			for j := 0; j < 25; j++ {
				_ = store.Put(ctx, "env:SHARED", "v")
				_, _ = store.Get(ctx, "env:SHARED")
			}
		}(i)
	}
	wg.Wait()
}

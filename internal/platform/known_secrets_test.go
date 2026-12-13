package platform

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hugo-ai/hugo/internal/store/platformadmin"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
)

type stubSecretsPort struct {
	vals map[string]string
}

func (s *stubSecretsPort) Get(_ context.Context, ref string) (string, error) {
	parsed, err := ports.ParseSecretRef(ref)
	if err != nil {
		return "", err
	}
	if v, ok := s.vals[parsed.String()]; ok {
		return v, nil
	}
	return "", ports.ErrNotFound
}

func (s *stubSecretsPort) Put(_ context.Context, ref string, value string) error {
	parsed, err := ports.ParseSecretRef(ref)
	if err != nil {
		return err
	}
	if s.vals == nil {
		s.vals = map[string]string{}
	}
	s.vals[parsed.String()] = value
	return nil
}

func TestCR023_ResolveSecretByNameAndMutationHook(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := newTestService(t)

	var mutatedEvents []struct {
		name   string
		status string
	}
	var leakedCipher bool
	svc.SetOnSecretMutated(func(_ context.Context, sec platformadmin.PlatformSecret) {
		mutatedEvents = append(mutatedEvents, struct {
			name   string
			status string
		}{name: sec.Name, status: sec.Status})
		if len(sec.Ciphertext) > 0 || len(sec.DEKWrapped) > 0 {
			leakedCipher = true
		}
	})

	const initialSecret = "GOCSPX-cr023-initial-secret-value"
	const rotatedSecret = "GOCSPX-cr023-rotated-secret-value"

	created, err := svc.CreateOrReplaceSecret(ctx, CreateSecretInput{
		Actor:       "operator@hugo.test",
		Name:        "HUGO_GOOGLE_OIDC_CLIENT_SECRET",
		Plane:       platformadmin.PlanePlatformManaged,
		Provider:    "google_oidc",
		Service:     "hugo-cloud",
		SecretValue: initialSecret,
	})
	if err != nil {
		t.Fatalf("CreateOrReplaceSecret: %v", err)
	}

	got, err := svc.ResolveSecretByName(ctx, "HUGO_GOOGLE_OIDC_CLIENT_SECRET")
	if err != nil {
		t.Fatalf("ResolveSecretByName(initial): %v", err)
	}
	if got != initialSecret {
		t.Fatalf("ResolveSecretByName(initial) = %q, want %q", got, initialSecret)
	}

	if _, err := svc.RotateSecret(ctx, RotateSecretInput{
		Actor:       "operator@hugo.test",
		SecretID:    created.Secret.ID,
		Plane:       platformadmin.PlanePlatformManaged,
		SecretValue: rotatedSecret,
	}); err != nil {
		t.Fatalf("RotateSecret: %v", err)
	}

	gotAfterRotate, err := svc.ResolveSecretByName(ctx, "HUGO_GOOGLE_OIDC_CLIENT_SECRET")
	if err != nil {
		t.Fatalf("ResolveSecretByName(rotated): %v", err)
	}
	if gotAfterRotate != rotatedSecret {
		t.Fatalf("ResolveSecretByName(rotated) = %q, want %q", gotAfterRotate, rotatedSecret)
	}

	if len(mutatedEvents) != 2 ||
		mutatedEvents[0].name != "HUGO_GOOGLE_OIDC_CLIENT_SECRET" ||
		mutatedEvents[1].name != "HUGO_GOOGLE_OIDC_CLIENT_SECRET" {
		t.Fatalf("unexpected mutatedEvents before revoke = %+v", mutatedEvents)
	}
	if leakedCipher {
		t.Fatal("OnSecretMutated received non-empty ciphertext or wrapped DEK")
	}

	if _, err := svc.RevokeSecret(ctx, "operator@hugo.test", created.Secret.ID, "rotate off"); err != nil {
		t.Fatalf("RevokeSecret: %v", err)
	}
	if len(mutatedEvents) != 3 ||
		mutatedEvents[2].name != "HUGO_GOOGLE_OIDC_CLIENT_SECRET" ||
		mutatedEvents[2].status != platformadmin.SecretStatusRevoked {
		t.Fatalf("OnSecretMutated not fired on revoke: got %+v", mutatedEvents)
	}
	if leakedCipher {
		t.Fatal("OnSecretMutated received non-empty ciphertext or wrapped DEK after revoke")
	}
	if _, err := svc.ResolveSecretByName(ctx, "HUGO_GOOGLE_OIDC_CLIENT_SECRET"); !errors.Is(err, ErrAlreadyRevoked) {
		t.Fatalf("ResolveSecretByName(revoked) err = %v, want ErrAlreadyRevoked", err)
	}
	if _, err := svc.ResolveSecretByName(ctx, "DOES_NOT_EXIST"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("ResolveSecretByName(missing) err = %v, want ErrNotFound", err)
	}
	if _, err := svc.ResolveSecretByName(ctx, "   "); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("ResolveSecretByName(blank) err = %v, want ErrInvalidInput", err)
	}
}

func TestCR023_ProbeKnownSecretStatusesMetadataOnly(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "probe_test.db")
	st, err := platformadmin.Open(ctx, platformadmin.DialectSQLite, dbPath)
	if err != nil {
		t.Fatalf("platformadmin.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	sqlDB, err := st.DB().DB()
	if err != nil {
		t.Fatalf("DB(): %v", err)
	}
	if err := platformadmin.ApplySQLiteSchema(ctx, sqlDB); err != nil {
		t.Fatalf("ApplySQLiteSchema: %v", err)
	}
	wrapper, err := vault.NewLocalKeyRingFromString("test-v1:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatalf("NewLocalKeyRingFromString: %v", err)
	}
	cipher, err := vault.NewEnvelopeCipher(wrapper)
	if err != nil {
		t.Fatalf("NewEnvelopeCipher: %v", err)
	}

	const (
		gsmGooglePlain  = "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-return"
		envGeminiPlain  = "AIzaSy-super-secret-env-value-never-return"
		gsmXaiPlain     = "xai-super-secret-pointer-value-never-return"
		customFlyID     = "custom-prod-fly-token"
		gsmCustomFlyVal = "fo1-super-secret-custom-gsm-never-return"
	)

	secrets := &stubSecretsPort{
		vals: map[string]string{
			"gsm:hugo-google-oidc-client-secret": gsmGooglePlain,
			"env:GEMINI_API_KEY":                 envGeminiPlain,
			"env:XAI_API_KEY":                    "gsm:hugo-xai-api-key",
			"gsm:hugo-xai-api-key":               gsmXaiPlain,
			"env:KERNEL_API_KEY":                 "gsm:hugo-kernel-missing",
			"env:BIFROST_ADMIN_KEY":              "__GENERATE_HEX32__",
			"gsm:" + customFlyID:                 gsmCustomFlyVal,
		},
	}

	svc, err := NewService(Config{
		Store:     st,
		Cipher:    cipher,
		Secrets:   secrets,
		SecretIDs: ParseSecretIDsJSON(`{"FLY_API_TOKEN":"` + customFlyID + `"}`),
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	statuses := svc.ProbeKnownSecretStatuses(ctx)
	if len(statuses) != len(KnownPlatformSecretSpecs) {
		t.Fatalf("len(statuses) = %d, want %d", len(statuses), len(KnownPlatformSecretSpecs))
	}

	byKey := make(map[string]ExternalSecretStatus, len(statuses))
	for _, s := range statuses {
		byKey[s.Key] = s
		for _, forbidden := range []string{gsmGooglePlain, envGeminiPlain, gsmXaiPlain, gsmCustomFlyVal} {
			if strings.Contains(s.SecretRef, forbidden) || strings.Contains(s.Key, forbidden) {
				t.Fatalf("ProbeKnownSecretStatuses leaked secret plaintext %q in %+v", forbidden, s)
			}
		}
	}

	assertStatus := func(key string, wantConfigured bool, wantSource ExternalSecretSource, wantRef string) {
		t.Helper()
		got, ok := byKey[key]
		if !ok {
			t.Fatalf("missing key %q in probed statuses", key)
		}
		if got.Configured != wantConfigured || got.Source != wantSource || got.SecretRef != wantRef {
			t.Fatalf("status[%s] = %+v, want configured=%v source=%s ref=%q", key, got, wantConfigured, wantSource, wantRef)
		}
	}

	assertStatus("HUGO_GOOGLE_OIDC_CLIENT_SECRET", true, ExternalSecretSourceGSM, "gsm:hugo-google-oidc-client-secret")
	assertStatus("GEMINI_API_KEY", true, ExternalSecretSourceEnv, "env:GEMINI_API_KEY")
	assertStatus("XAI_API_KEY", true, ExternalSecretSourceGSM, "gsm:hugo-xai-api-key")
	assertStatus("FLY_API_TOKEN", true, ExternalSecretSourceGSM, "gsm:"+customFlyID)
	assertStatus("KERNEL_API_KEY", false, ExternalSecretSourceNone, "")
	assertStatus("BIFROST_ADMIN_KEY", false, ExternalSecretSourceNone, "")
	assertStatus("E2B_API_KEY", false, ExternalSecretSourceNone, "")
}

func TestCR023_ParseSecretIDsJSON(t *testing.T) {
	if got := ParseSecretIDsJSON(""); got != nil {
		t.Fatalf("ParseSecretIDsJSON(empty) = %v, want nil", got)
	}
	if got := ParseSecretIDsJSON("not-json"); got != nil {
		t.Fatalf("ParseSecretIDsJSON(invalid) = %v, want nil", got)
	}
	got := ParseSecretIDsJSON(`{"GEMINI_API_KEY":"hugo-dev-gemini","EMPTY":"   "}`)
	if len(got) != 1 || got["GEMINI_API_KEY"] != "hugo-dev-gemini" {
		t.Fatalf("ParseSecretIDsJSON(valid) = %v, want single key GEMINI_API_KEY", got)
	}
}

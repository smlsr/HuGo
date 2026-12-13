package bifrost_test

import (
	"context"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	platformsvc "github.com/hugo-ai/hugo/internal/platform"
	platformbifrost "github.com/hugo-ai/hugo/internal/platform/bifrost"
	"github.com/hugo-ai/hugo/internal/store/platformadmin"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
)

func newTestStackWithOpts(
	t *testing.T,
	sup platformbifrost.RuntimeSupervisor,
	vv platformbifrost.VertexVerifier,
	mirror platformsvc.MirrorAuditFunc,
) (*platformbifrost.Service, *platformsvc.Service, *platformadmin.Store) {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "r1_bifrost_test.db")
	paStore, err := platformadmin.Open(ctx, platformadmin.DialectSQLite, dbPath)
	if err != nil {
		t.Fatalf("platformadmin.Open: %v", err)
	}
	t.Cleanup(func() { _ = paStore.Close() })
	sqlDB, err := paStore.DB().DB()
	if err != nil {
		t.Fatalf("paStore.DB().DB(): %v", err)
	}
	if err := platformadmin.ApplySQLiteSchema(ctx, sqlDB); err != nil {
		t.Fatalf("ApplySQLiteSchema: %v", err)
	}

	wrapper, err := vault.NewLocalKeyRingFromString("test-kms-v1:" + hex.EncodeToString([]byte(strings.Repeat("R", 32))))
	if err != nil {
		t.Fatalf("NewLocalKeyRingFromString: %v", err)
	}
	cipher, err := vault.NewEnvelopeCipher(wrapper)
	if err != nil {
		t.Fatalf("NewEnvelopeCipher: %v", err)
	}
	clk := fixedClock{now: time.Date(2026, 12, 12, 16, 0, 0, 0, time.UTC)}
	paSvc, err := platformsvc.NewService(platformsvc.Config{
		Store:       paStore,
		Cipher:      cipher,
		MirrorAudit: mirror,
		Clock:       clk,
	})
	if err != nil {
		t.Fatalf("platformsvc.NewService: %v", err)
	}
	svc, err := platformbifrost.NewService(platformbifrost.ServiceConfig{
		PlatformService:        paSvc,
		Supervisor:             sup,
		VertexVerifier:         vv,
		MirrorAudit:            mirror,
		DefaultBackendMode:     platformbifrost.GoogleBackendVertex,
		DefaultVertexProjectID: platformbifrost.DefaultVertexProjectID,
		DefaultVertexRegion:    platformbifrost.DefaultVertexRegion,
		DefaultReloadMode:      platformbifrost.ReloadModeReloadOrRestart,
		Clock:                  clk,
	})
	if err != nil {
		t.Fatalf("bifrost.NewService: %v", err)
	}
	return svc, paSvc, paStore
}

func TestR1_01_NewFromAppCloudEmptyHealthzFailsClosed(t *testing.T) {
	ctx := context.Background()
	_, paSvc, _ := newTestStackWithOpts(t, nil, nil, nil)

	t.Setenv("HUGO_ENV", "dev")
	t.Setenv("BIFROST_BASE_URL", "")
	t.Setenv("BIFROST_HEALTHZ_URL", "")
	t.Setenv("BIFROST_RELOAD_URL", "")
	t.Setenv("BIFROST_RESTART_URL", "")
	t.Setenv("BIFROST_PID_FILE", "")
	t.Setenv("HUGO_FAKES_URL", "")
	t.Setenv("GOOGLE_GEMINI_BACKEND_MODE", "google_vertex")
	t.Setenv("VERTEX_PROJECT_ID", "hugo-517401")
	t.Setenv("VERTEX_REGION", "us-central1")

	svc, err := platformbifrost.NewFromApp(nil, paSvc)
	if err != nil {
		t.Fatalf("NewFromApp(dev): %v", err)
	}

	st, err := svc.Status(ctx)
	if err != nil {
		t.Fatalf("Status(dev): %v", err)
	}
	if st.HealthzVerified || st.Health != "degraded" {
		t.Fatalf("cloud empty healthz must fail closed: HealthzVerified=%v Health=%q", st.HealthzVerified, st.Health)
	}

	if _, err := svc.Restart(ctx, platformbifrost.LifecycleInput{Actor: "operator@hugo.test"}); !errors.Is(err, platformbifrost.ErrUnavailable) {
		t.Fatalf("Restart(dev, no hooks) err = %v, want ErrUnavailable", err)
	}
	if _, err := svc.Reload(ctx, platformbifrost.LifecycleInput{Actor: "operator@hugo.test"}); !errors.Is(err, platformbifrost.ErrUnavailable) {
		t.Fatalf("Reload(dev, no hooks) err = %v, want ErrUnavailable", err)
	}

	// Direct supervisor check confirms ErrHealthzFailed when OfflineDefaultHealthy=false and HealthzURL=="".
	sup := platformbifrost.NewHTTPSupervisor(platformbifrost.SupervisorConfig{
		OfflineDefaultHealthy: false,
		AllowNoopRestart:      false,
	})
	if _, err := sup.CheckHealthz(ctx); !errors.Is(err, platformbifrost.ErrHealthzFailed) {
		t.Fatalf("CheckHealthz(cloud, empty) err = %v, want ErrHealthzFailed", err)
	}
	if err := sup.Restart(ctx, platformbifrost.ConfigDocument{}); !errors.Is(err, platformbifrost.ErrUnavailable) {
		t.Fatalf("Restart(cloud, no hooks) err = %v, want ErrUnavailable", err)
	}
}

func TestR1_01_LocalNoopRestartStillVerifiesHealthz(t *testing.T) {
	ctx := context.Background()
	_, paSvc, _ := newTestStackWithOpts(t, nil, nil, nil)

	var (
		hits        atomic.Int32
		healthzCode atomic.Int32
	)
	healthzCode.Store(http.StatusOK)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			http.NotFound(w, r)
			return
		}
		hits.Add(1)
		code := int(healthzCode.Load())
		w.WriteHeader(code)
		if code == http.StatusOK {
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		} else {
			_, _ = w.Write([]byte(`{"status":"degraded"}`))
		}
	}))
	defer srv.Close()

	t.Setenv("HUGO_ENV", "local")
	t.Setenv("BIFROST_BASE_URL", srv.URL)
	t.Setenv("BIFROST_HEALTHZ_URL", srv.URL+"/healthz")
	t.Setenv("BIFROST_RELOAD_URL", "")
	t.Setenv("BIFROST_RESTART_URL", "")
	t.Setenv("BIFROST_PID_FILE", "")
	t.Setenv("GOOGLE_GEMINI_BACKEND_MODE", "google_vertex")
	t.Setenv("VERTEX_PROJECT_ID", "hugo-517401")
	t.Setenv("VERTEX_REGION", "us-central1")

	svc, err := platformbifrost.NewFromApp(nil, paSvc)
	if err != nil {
		t.Fatalf("NewFromApp(local): %v", err)
	}

	st, err := svc.Reload(ctx, platformbifrost.LifecycleInput{Actor: "operator@hugo.test", Reason: "local noop restart"})
	if err != nil {
		t.Fatalf("Reload(local) err = %v", err)
	}
	if !st.HealthzVerified || st.LastActionOutcome != "fallback_restart_ok" {
		t.Fatalf("Reload(local) unexpected status: HealthzVerified=%v LastActionOutcome=%q", st.HealthzVerified, st.LastActionOutcome)
	}
	if hits.Load() < 1 {
		t.Fatalf("expected >=1 real /healthz hit, got %d", hits.Load())
	}

	healthzCode.Store(http.StatusServiceUnavailable)
	if _, err := svc.Reload(ctx, platformbifrost.LifecycleInput{Actor: "operator@hugo.test"}); !errors.Is(err, platformbifrost.ErrHealthzFailed) {
		t.Fatalf("Reload(local, 503 healthz) err = %v, want ErrHealthzFailed", err)
	}
}

func TestR1_02_RevokedProviderShowsRevokedAcrossListStatusConfigTest(t *testing.T) {
	ctx := context.Background()
	svc, paSvc, _ := newTestStackWithOpts(t, nil, nil, nil)

	if _, err := svc.PutProviderSecret(ctx, platformbifrost.PutProviderSecretInput{
		Actor:       "platform-admin@hugo.test",
		ProviderID:  platformbifrost.ProviderOpenAI,
		Plane:       platformbifrost.PlanePlatformManaged,
		SecretValue: "sk-r102-openai-sentinel-1234567890",
		Reason:      "seed openai key",
	}); err != nil {
		t.Fatalf("PutProviderSecret(openai): %v", err)
	}

	// Insert an ad-hoc non-canonical service=bifrost secret with provider=openai;
	// canonical name filtering must prevent it from shadowing bifrost/openai/api_key.
	if _, err := paSvc.CreateOrReplaceSecret(ctx, platformsvc.CreateSecretInput{
		Actor:     "platform-admin@hugo.test",
		Name:      "bifrost/adhoc-shadow/api_key",
		Plane:     platformbifrost.PlanePlatformManaged,
		Provider:  platformbifrost.ProviderOpenAI,
		Service:   platformbifrost.SecretServiceBifrost,
		SecretRef: "gsm://hugo-517401/adhoc-openai",
		Reason:    "ad-hoc row must not shadow canonical pool",
	}); err != nil {
		t.Fatalf("CreateOrReplaceSecret(adhoc): %v", err)
	}

	revoked, err := svc.RevokeProviderSecret(ctx, platformbifrost.RevokeProviderSecretInput{
		Actor:      "platform-admin@hugo.test",
		ProviderID: platformbifrost.ProviderOpenAI,
		Reason:     "revoke canonical openai pool",
	})
	if err != nil {
		t.Fatalf("RevokeProviderSecret(openai): %v", err)
	}
	if revoked.Health != "revoked" || revoked.Version != "revoked" {
		t.Fatalf("RevokeProviderSecret result = %+v, want revoked", revoked)
	}

	pools, err := svc.ListProviders(ctx)
	if err != nil {
		t.Fatalf("ListProviders: %v", err)
	}
	foundOpenAI := false
	for _, p := range pools {
		if p.ProviderID == platformbifrost.ProviderOpenAI {
			foundOpenAI = true
			if p.Health != "revoked" || p.Version != "revoked" {
				t.Fatalf("ListProviders openai = %+v, want health=revoked version=revoked", p)
			}
		}
	}
	if !foundOpenAI {
		t.Fatalf("openai pool missing from ListProviders")
	}

	st, err := svc.Status(ctx)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.SecretRevisions[platformbifrost.ProviderOpenAI] != "revoked" {
		t.Fatalf("Status.SecretRevisions[openai] = %q, want revoked", st.SecretRevisions[platformbifrost.ProviderOpenAI])
	}
	for _, ap := range st.ActiveProviderPools {
		if ap == platformbifrost.ProviderOpenAI {
			t.Fatalf("revoked openai must not appear in ActiveProviderPools: %v", st.ActiveProviderPools)
		}
	}

	cfg, err := svc.GetConfig(ctx)
	if err != nil {
		t.Fatalf("GetConfig: %v", err)
	}
	if cfg.SecretRevisions[platformbifrost.ProviderOpenAI] != "revoked" {
		t.Fatalf("GetConfig.SecretRevisions[openai] = %q, want revoked", cfg.SecretRevisions[platformbifrost.ProviderOpenAI])
	}

	probe, err := svc.TestProvider(ctx, platformbifrost.ProviderOpenAI)
	if err != nil {
		t.Fatalf("TestProvider(openai): %v", err)
	}
	if probe.OK || probe.Health != "revoked" {
		t.Fatalf("TestProvider(revoked openai) = %+v, want OK=false Health=revoked", probe)
	}
}

func TestR1_02_RepeatRevokeReturnsAlreadyRevokedWithRefusalAudit(t *testing.T) {
	ctx := context.Background()
	svc, _, paStore := newTestStackWithOpts(t, nil, nil, nil)

	if _, err := svc.PutProviderSecret(ctx, platformbifrost.PutProviderSecretInput{
		Actor:       "platform-admin@hugo.test",
		ProviderID:  platformbifrost.ProviderXAI,
		Plane:       platformbifrost.PlanePlatformManaged,
		SecretValue: "xai-r102-repeat-revoke-sentinel-12345",
		Reason:      "seed xai key",
	}); err != nil {
		t.Fatalf("PutProviderSecret(xai): %v", err)
	}

	if _, err := svc.RevokeProviderSecret(ctx, platformbifrost.RevokeProviderSecretInput{
		Actor:      "platform-admin@hugo.test",
		ProviderID: platformbifrost.ProviderXAI,
		Reason:     "first revoke",
	}); err != nil {
		t.Fatalf("first RevokeProviderSecret(xai): %v", err)
	}

	_, err := svc.RevokeProviderSecret(ctx, platformbifrost.RevokeProviderSecretInput{
		Actor:      "platform-admin@hugo.test",
		ProviderID: platformbifrost.ProviderXAI,
		Reason:     "second revoke must 409",
	})
	if !errors.Is(err, platformsvc.ErrAlreadyRevoked) {
		t.Fatalf("repeat RevokeProviderSecret err = %v, want platformsvc.ErrAlreadyRevoked", err)
	}

	rows, err := paStore.Audit().List(ctx, 50)
	if err != nil {
		t.Fatalf("Audit.List: %v", err)
	}
	sawRefusal := false
	for _, row := range rows {
		if row.Action == "platform.secret.revoke" && row.Outcome == "deny" {
			sawRefusal = true
			break
		}
	}
	if !sawRefusal {
		t.Fatalf("expected deny refusal audit row for repeat revoke")
	}
	if _, err := paStore.Audit().VerifyChain(ctx); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
}

func TestR1_03_VertexRejectsSecretValue(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := newTestStackWithOpts(t, nil, nil, nil)

	_, err := svc.PutProviderSecret(ctx, platformbifrost.PutProviderSecretInput{
		Actor:             "platform-admin@hugo.test",
		ProviderID:        platformbifrost.ProviderGoogle,
		GoogleBackendMode: platformbifrost.GoogleBackendVertex,
		SecretValue:       "AIzaSyVertexMustRejectStaticKey1234567",
	})
	if !errors.Is(err, platformbifrost.ErrInvalidInput) {
		t.Fatalf("PutProviderSecret(google_vertex + secret_value) err = %v, want ErrInvalidInput", err)
	}
}

func TestR1_03_VertexRejectsTenantOrRawMaterialRef(t *testing.T) {
	ctx := context.Background()
	svc, _, paStore := newTestStackWithOpts(t, nil, nil, nil)

	badRefs := []struct {
		ref        string
		wantValErr bool
	}{
		{"gsm://hugo-517401/tenant-acme", true},
		{"env:AIzaSyRawMaterialNeverAllow12345678", false},
		{"adc://bad", false},
		{"http://example.com/secret", false},
	}

	for _, tc := range badRefs {
		_, err := svc.PutProviderSecret(ctx, platformbifrost.PutProviderSecretInput{
			Actor:             "platform-admin@hugo.test",
			ProviderID:        platformbifrost.ProviderGoogleVertex,
			GoogleBackendMode: platformbifrost.GoogleBackendVertex,
			SecretRef:         tc.ref,
		})
		if err == nil {
			t.Fatalf("expected error for invalid google_vertex secret_ref %q", tc.ref)
		}
		if tc.wantValErr {
			var valErr *platformsvc.ValidationError
			if !errors.As(err, &valErr) {
				t.Fatalf("ref %q err = %v, want *platformsvc.ValidationError", tc.ref, err)
			}
		} else if !errors.Is(err, platformbifrost.ErrInvalidInput) {
			t.Fatalf("ref %q err = %v, want ErrInvalidInput", tc.ref, err)
		}
	}

	// Verify NO audit metadata row recorded any of the rejected secret_ref values.
	rows, err := paStore.Audit().List(ctx, 100)
	if err != nil {
		t.Fatalf("Audit.List: %v", err)
	}
	for _, row := range rows {
		if _, hasRef := row.Metadata["secret_ref"]; hasRef {
			t.Fatalf("audit row %s must not store raw secret_ref in metadata: %+v", row.ID, row.Metadata)
		}
		for _, tc := range badRefs {
			if strings.Contains(row.Reason, tc.ref) {
				t.Fatalf("audit row %s reason leaked rejected secret_ref %q", row.ID, tc.ref)
			}
		}
	}
}

func TestR1_03_VertexPersistsCustomRef(t *testing.T) {
	ctx := context.Background()
	svc, _, paStore := newTestStackWithOpts(t, nil, nil, nil)

	const customRef1 = "gsm://hugo-517401/vertex-wif-binding"
	const customRef2 = "adc://hugo-517401/us-east1/vertex-ai"

	p1, err := svc.PutProviderSecret(ctx, platformbifrost.PutProviderSecretInput{
		Actor:             "platform-admin@hugo.test",
		ProviderID:        platformbifrost.ProviderGoogleVertex,
		GoogleBackendMode: platformbifrost.GoogleBackendVertex,
		SecretRef:         customRef1,
		VertexProjectID:   "hugo-517401",
		VertexRegion:      "us-central1",
	})
	if err != nil {
		t.Fatalf("PutProviderSecret(vertex customRef1): %v", err)
	}
	if p1.SecretID == "" || p1.SecretRef != customRef1 || p1.Version != "v1" || !strings.HasPrefix(p1.Fingerprint, "sha256:") || p1.AuditID == "" {
		t.Fatalf("unexpected persisted vertex pool p1: %+v", p1)
	}

	pools, err := svc.ListProviders(ctx)
	if err != nil {
		t.Fatalf("ListProviders: %v", err)
	}
	var gotGoogle platformbifrost.ProviderPool
	for _, p := range pools {
		if p.ProviderID == platformbifrost.ProviderGoogle {
			gotGoogle = p
		}
	}
	if gotGoogle.SecretRef != customRef1 || gotGoogle.SecretID != p1.SecretID {
		t.Fatalf("ListProviders google pool = %+v, want persisted SecretRef=%q SecretID=%q", gotGoogle, customRef1, p1.SecretID)
	}

	p2, err := svc.PutProviderSecret(ctx, platformbifrost.PutProviderSecretInput{
		Actor:             "platform-admin@hugo.test",
		ProviderID:        platformbifrost.ProviderGoogleVertex,
		GoogleBackendMode: platformbifrost.GoogleBackendVertex,
		SecretRef:         customRef2,
		VertexProjectID:   "hugo-517401",
		VertexRegion:      "us-east1",
	})
	if err != nil {
		t.Fatalf("PutProviderSecret(vertex customRef2): %v", err)
	}
	if p2.SecretID != p1.SecretID || p2.SecretRef != customRef2 || p2.VertexRegion != "us-east1" {
		t.Fatalf("unexpected rotated vertex pool p2: %+v", p2)
	}

	// Ensure no audit row leaks raw secret_ref in metadata.
	rows, err := paStore.Audit().List(ctx, 50)
	if err != nil {
		t.Fatalf("Audit.List: %v", err)
	}
	for _, row := range rows {
		if _, hasRef := row.Metadata["secret_ref"]; hasRef {
			t.Fatalf("audit row %s leaked secret_ref in metadata: %+v", row.ID, row.Metadata)
		}
	}
}

func TestR1_03_ModeSwitchPreservesCustomConfigText(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := newTestStackWithOpts(t, nil, nil, nil)

	const customCfg = `{"plane":"platform_managed","governance":{"is_vk_mandatory":true,"custom_flag":"preserve-me"},"providers":{"vertex":{"auth":"adc","project_id":"hugo-517401","region":"us-central1"}}}`
	if _, err := svc.PutConfig(ctx, platformbifrost.PutConfigInput{
		Actor:             "platform-admin@hugo.test",
		GoogleBackendMode: platformbifrost.GoogleBackendVertex,
		ConfigText:        customCfg,
		Reason:            "operator custom config",
	}); err != nil {
		t.Fatalf("PutConfig(custom): %v", err)
	}

	// Switch to google_ai_studio via PutProviderSecret: custom ConfigText must survive intact!
	if _, err := svc.PutProviderSecret(ctx, platformbifrost.PutProviderSecretInput{
		Actor:             "platform-admin@hugo.test",
		ProviderID:        platformbifrost.ProviderGoogleAIStudio,
		GoogleBackendMode: platformbifrost.GoogleBackendAIStudio,
		SecretValue:       "AIzaSyModeSwitchPreserveCustom12345678",
	}); err != nil {
		t.Fatalf("PutProviderSecret(ai_studio): %v", err)
	}
	cfg1, err := svc.GetConfig(ctx)
	if err != nil {
		t.Fatalf("GetConfig after ai_studio switch: %v", err)
	}
	if cfg1.GoogleBackendMode != platformbifrost.GoogleBackendAIStudio || cfg1.ConfigText != customCfg {
		t.Fatalf("mode switch overwrote custom config_text: mode=%q config=%s", cfg1.GoogleBackendMode, cfg1.ConfigText)
	}

	// Switch back to google_vertex on us-east1: custom ConfigText must STILL survive!
	if _, err := svc.PutProviderSecret(ctx, platformbifrost.PutProviderSecretInput{
		Actor:             "platform-admin@hugo.test",
		ProviderID:        platformbifrost.ProviderGoogleVertex,
		GoogleBackendMode: platformbifrost.GoogleBackendVertex,
		VertexProjectID:   "hugo-517401",
		VertexRegion:      "us-east1",
	}); err != nil {
		t.Fatalf("PutProviderSecret(vertex): %v", err)
	}
	cfg2, err := svc.GetConfig(ctx)
	if err != nil {
		t.Fatalf("GetConfig after vertex switch: %v", err)
	}
	if cfg2.GoogleBackendMode != platformbifrost.GoogleBackendVertex || cfg2.DefaultVertexRegion != "us-east1" || cfg2.ConfigText != customCfg {
		t.Fatalf("vertex switch overwrote custom config_text: mode=%q region=%q config=%s", cfg2.GoogleBackendMode, cfg2.DefaultVertexRegion, cfg2.ConfigText)
	}
}

func TestR1_04_AIStudioModeRejectsInvalidProjectID(t *testing.T) {
	ctx := context.Background()
	svc, paSvc, _ := newTestStackWithOpts(t, nil, nil, nil)

	// 1. ValidateConfig & PutConfig in google_ai_studio mode reject flag-like/invalid project_id and region.
	val, err := svc.ValidateConfig(ctx, platformbifrost.PutConfigInput{
		Actor:                  "platform-admin@hugo.test",
		GoogleBackendMode:      platformbifrost.GoogleBackendAIStudio,
		DefaultVertexProjectID: "--apply",
		DefaultVertexRegion:    "us-central1",
	})
	if err != nil {
		t.Fatalf("ValidateConfig unexpected hard err: %v", err)
	}
	if val.OK {
		t.Fatalf("expected ValidateConfig to reject --apply project_id in google_ai_studio mode")
	}

	if _, err := svc.PutConfig(ctx, platformbifrost.PutConfigInput{
		Actor:                  "platform-admin@hugo.test",
		GoogleBackendMode:      platformbifrost.GoogleBackendAIStudio,
		DefaultVertexProjectID: "--apply",
		DefaultVertexRegion:    "us-central1",
	}); !errors.Is(err, platformbifrost.ErrInvalidInput) {
		t.Fatalf("PutConfig(ai_studio, --apply) err = %v, want ErrInvalidInput", err)
	}

	// 2. NewService rejects invalid env defaults.
	if _, err := platformbifrost.NewService(platformbifrost.ServiceConfig{
		PlatformService:        paSvc,
		DefaultVertexProjectID: "--apply",
	}); !errors.Is(err, platformbifrost.ErrInvalidInput) {
		t.Fatalf("NewService(--apply) err = %v, want ErrInvalidInput", err)
	}

	// 3. DefaultVertexVerifier defends in depth before exec.
	dvv := platformbifrost.NewDefaultVertexVerifier(platformbifrost.DefaultVertexVerifierConfig{
		Env:             "dev",
		ProvisionScript: "/bin/true",
	})
	if _, err := dvv.VerifyVertex(ctx, "--apply", "us-central1"); !errors.Is(err, platformbifrost.ErrInvalidInput) {
		t.Fatalf("VerifyVertex(--apply) err = %v, want ErrInvalidInput", err)
	}
	if _, err := dvv.VerifyVertex(ctx, "hugo-517401", "--region"); !errors.Is(err, platformbifrost.ErrInvalidInput) {
		t.Fatalf("VerifyVertex(--region) err = %v, want ErrInvalidInput", err)
	}
}

func TestR1_04_StatusSkipsVertexVerifierInAIStudioMode(t *testing.T) {
	ctx := context.Background()
	vv := &stubVertexVerifier{
		status: platformbifrost.VertexStatus{
			ProjectID:  platformbifrost.DefaultVertexProjectID,
			Region:     platformbifrost.DefaultVertexRegion,
			APIEnabled: true,
			IAMReady:   true,
			AuthMode:   platformbifrost.AuthModeADC,
		},
	}
	svc, _, _ := newTestStackWithOpts(t, nil, vv, nil)

	if _, err := svc.PutConfig(ctx, platformbifrost.PutConfigInput{
		Actor:             "platform-admin@hugo.test",
		GoogleBackendMode: platformbifrost.GoogleBackendAIStudio,
		Reason:            "switch to ai studio",
	}); err != nil {
		t.Fatalf("PutConfig(ai_studio): %v", err)
	}
	vv.calls.Store(0)

	st, err := svc.Status(ctx)
	if err != nil {
		t.Fatalf("Status(ai_studio): %v", err)
	}
	if vv.calls.Load() != 0 {
		t.Fatalf("VertexVerifier called %d times in google_ai_studio mode, want 0", vv.calls.Load())
	}
	if st.VertexAPIEnabled || st.VertexIAMReady {
		t.Fatalf("expected Vertex flags false in google_ai_studio mode, got api=%v iam=%v", st.VertexAPIEnabled, st.VertexIAMReady)
	}
}

type serialCheckingSupervisor struct {
	inFlight     atomic.Int32
	maxInFlight  atomic.Int32
	healthzCalls atomic.Int32
	clock        ports.Clock
}

func (s *serialCheckingSupervisor) track(fn func()) {
	cur := s.inFlight.Add(1)
	for {
		prev := s.maxInFlight.Load()
		if cur <= prev || s.maxInFlight.CompareAndSwap(prev, cur) {
			break
		}
	}
	defer s.inFlight.Add(-1)
	fn()
}

func (s *serialCheckingSupervisor) Reload(_ context.Context, _ platformbifrost.ConfigDocument) error {
	s.track(func() { time.Sleep(2 * time.Millisecond) })
	return nil
}

func (s *serialCheckingSupervisor) Restart(_ context.Context, _ platformbifrost.ConfigDocument) error {
	s.track(func() { time.Sleep(2 * time.Millisecond) })
	return nil
}

func (s *serialCheckingSupervisor) CheckHealthz(_ context.Context) (platformbifrost.HealthzResult, error) {
	var res platformbifrost.HealthzResult
	s.track(func() {
		s.healthzCalls.Add(1)
		time.Sleep(1 * time.Millisecond)
		res = platformbifrost.HealthzResult{
			Healthy:    true,
			StatusCode: http.StatusOK,
			CheckedAt:  s.clock.Now().UTC(),
			Detail:     "ok",
		}
	})
	return res, nil
}

func TestR1_05_ConcurrentReloadRestartSerialized(t *testing.T) {
	ctx := context.Background()
	sup := &serialCheckingSupervisor{clock: fixedClock{now: time.Date(2026, 12, 12, 16, 0, 0, 0, time.UTC)}}
	svc, _, _ := newTestStackWithOpts(t, sup, nil, nil)

	const workers = 16
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if idx%2 == 0 {
				_, err := svc.Reload(ctx, platformbifrost.LifecycleInput{Actor: "operator@hugo.test", Reason: "concurrent reload"})
				errs <- err
			} else {
				_, err := svc.Restart(ctx, platformbifrost.LifecycleInput{Actor: "operator@hugo.test", Reason: "concurrent restart"})
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent lifecycle op failed: %v", err)
		}
	}
	if sup.maxInFlight.Load() != 1 {
		t.Fatalf("maxInFlight = %d, want 1 (lifecycle ops must serialize)", sup.maxInFlight.Load())
	}
	if sup.healthzCalls.Load() != workers {
		t.Fatalf("healthzCalls = %d, want %d (exactly 1 probe per op, no redundant Status probe)", sup.healthzCalls.Load(), workers)
	}
}

func TestR1_06_PutConfigAuditAndRevisionAtomic(t *testing.T) {
	ctx := context.Background()
	mirrorErr := errors.New("simulated mirror failure")
	svc, _, paStore := newTestStackWithOpts(t, nil, nil, func(_ context.Context, _ platformadmin.PlatformAdminAudit) error {
		return mirrorErr
	})

	_, err := svc.PutConfig(ctx, platformbifrost.PutConfigInput{
		Actor:               "platform-admin@hugo.test",
		DefaultVertexRegion: "us-east1",
		Reason:              "must roll back atomically",
	})
	if !errors.Is(err, mirrorErr) {
		t.Fatalf("PutConfig err = %v, want %v", err, mirrorErr)
	}

	audits, err := paStore.Audit().List(ctx, 50)
	if err != nil {
		t.Fatalf("Audit.List: %v", err)
	}
	if len(audits) != 0 {
		t.Fatalf("expected 0 audit rows after failed tx, got %d", len(audits))
	}
	if _, err := paStore.ConfigRevisions().GetLatest(ctx, platformadmin.ConfigComponentBifrost); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected 0 bifrost config revisions after failed tx, got err=%v", err)
	}
}

func TestR1_06_ConcurrentPartialPutConfigNoLostUpdate(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := newTestStackWithOpts(t, nil, nil, nil)

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, err := svc.PutConfig(ctx, platformbifrost.PutConfigInput{
			Actor:               "operator@hugo.test",
			DefaultVertexRegion: "us-east1",
			Reason:              "update region",
		})
		errs <- err
	}()
	go func() {
		defer wg.Done()
		_, err := svc.PutConfig(ctx, platformbifrost.PutConfigInput{
			Actor: "platform-admin@hugo.test",
			Routing: &platformbifrost.RoutingPolicy{
				DefaultProvider: platformbifrost.ProviderAnthropic,
				FallbackOrder:   []string{platformbifrost.ProviderAnthropic, platformbifrost.ProviderGoogle},
			},
			Reason: "update routing",
		})
		errs <- err
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent partial PutConfig failed: %v", err)
		}
	}

	final, err := svc.GetConfig(ctx)
	if err != nil {
		t.Fatalf("GetConfig: %v", err)
	}
	if final.RevisionNumber != 2 {
		t.Fatalf("RevisionNumber = %d, want 2", final.RevisionNumber)
	}
	if final.DefaultVertexRegion != "us-east1" {
		t.Fatalf("lost region update: DefaultVertexRegion = %q, want us-east1", final.DefaultVertexRegion)
	}
	if final.Routing.DefaultProvider != platformbifrost.ProviderAnthropic {
		t.Fatalf("lost routing update: DefaultProvider = %q, want anthropic", final.Routing.DefaultProvider)
	}
}

func TestR1_06_AuditMirroredToAuditEvents(t *testing.T) {
	ctx := context.Background()
	var (
		mu       sync.Mutex
		mirrored []platformadmin.PlatformAdminAudit
	)
	svc, _, _ := newTestStackWithOpts(t, nil, nil, func(_ context.Context, ev platformadmin.PlatformAdminAudit) error {
		mu.Lock()
		mirrored = append(mirrored, ev)
		mu.Unlock()
		return nil
	})

	if _, err := svc.PutConfig(ctx, platformbifrost.PutConfigInput{
		Actor:               "platform-admin@hugo.test",
		DefaultVertexRegion: "us-east1",
	}); err != nil {
		t.Fatalf("PutConfig: %v", err)
	}
	if _, err := svc.Reload(ctx, platformbifrost.LifecycleInput{Actor: "operator@hugo.test"}); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if _, err := svc.Restart(ctx, platformbifrost.LifecycleInput{Actor: "operator@hugo.test"}); err != nil {
		t.Fatalf("Restart: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	actions := map[string]bool{}
	for _, ev := range mirrored {
		actions[ev.Action] = true
	}
	for _, want := range []string{"bifrost.config.put", "bifrost.config.reload", "bifrost.service.restart"} {
		if !actions[want] {
			t.Fatalf("mirror did not receive action %q (got %v)", want, actions)
		}
	}
}

func TestR1_07_NestedCrossPlaneRejected(t *testing.T) {
	nestedKey := map[string]any{
		"meta": map[string]any{
			"routing": []any{
				map[string]any{"tenant_id": "acct_acme"},
			},
		},
	}
	if err := platformbifrost.ValidatePlaneSeparation("", "", nestedKey); !errors.Is(err, platformbifrost.ErrCrossPlaneForbidden) {
		t.Fatalf("nested tenant_id err = %v, want ErrCrossPlaneForbidden", err)
	}

	nestedVal := map[string]any{
		"a": map[string]any{
			"b": "tenant_byok:acme",
		},
	}
	if err := platformbifrost.ValidatePlaneSeparation("", "", nestedVal); !errors.Is(err, platformbifrost.ErrCrossPlaneForbidden) {
		t.Fatalf("nested tenant_byok value err = %v, want ErrCrossPlaneForbidden", err)
	}

	// Exceeding max walk depth (32) fails closed with ErrInvalidInput.
	deep := map[string]any{"leaf": "ok"}
	for i := 0; i < 35; i++ {
		deep = map[string]any{"n": deep}
	}
	if err := platformbifrost.ValidatePlaneSeparation("", "", deep); !errors.Is(err, platformbifrost.ErrInvalidInput) {
		t.Fatalf("overly deep map err = %v, want ErrInvalidInput", err)
	}
}

func TestR1_08_PEMRejected(t *testing.T) {
	fallback := platformbifrost.ConfigDocument{
		GoogleBackendMode:      platformbifrost.GoogleBackendVertex,
		DefaultVertexProjectID: platformbifrost.DefaultVertexProjectID,
		DefaultVertexRegion:    platformbifrost.DefaultVertexRegion,
		ReloadMode:             platformbifrost.ReloadModeReloadOrRestart,
		Routing:                platformbifrost.DefaultRoutingPolicy(),
	}

	pemCfg := `{"providers":{"vertex":{"note":"-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0B\n-----END PRIVATE KEY-----"}}}`
	_, msgs, err := platformbifrost.ValidateConfigDocument(platformbifrost.PutConfigInput{
		ConfigText: pemCfg,
	}, fallback)
	if !errors.Is(err, platformbifrost.ErrInvalidInput) {
		t.Fatalf("PEM config err = %v (msgs=%v), want ErrInvalidInput", err, msgs)
	}

	rsaPEMCfg := `{"providers":{"vertex":{"note":"-----BEGIN RSA PRIVATE KEY-----\nMIIE...\n-----END RSA PRIVATE KEY-----"}}}`
	if _, _, err := platformbifrost.ValidateConfigDocument(platformbifrost.PutConfigInput{
		ConfigText: rsaPEMCfg,
	}, fallback); !errors.Is(err, platformbifrost.ErrInvalidInput) {
		t.Fatalf("RSA PEM config err = %v, want ErrInvalidInput", err)
	}
}

func TestR1_08_InlineAdminPasswordAndKeysValueRejected(t *testing.T) {
	fallback := platformbifrost.ConfigDocument{
		GoogleBackendMode:      platformbifrost.GoogleBackendVertex,
		DefaultVertexProjectID: platformbifrost.DefaultVertexProjectID,
		DefaultVertexRegion:    platformbifrost.DefaultVertexRegion,
		ReloadMode:             platformbifrost.ReloadModeReloadOrRestart,
		Routing:                platformbifrost.DefaultRoutingPolicy(),
	}

	cases := []struct {
		name string
		cfg  string
	}{
		{
			name: "inline admin_password",
			cfg:  `{"auth_config":{"admin_username":"admin","admin_password":"plaintext-password-123"}}`,
		},
		{
			name: "inline keys value",
			cfg:  `{"providers":{"openai":{"keys":[{"name":"primary","value":"not-a-secret-ref"}]}}}`,
		},
		{
			name: "nested auth_credentials api_key",
			cfg:  `{"auth_credentials":{"api_key":"inline-secret-value"}}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, msgs, err := platformbifrost.ValidateConfigDocument(platformbifrost.PutConfigInput{
				ConfigText: tc.cfg,
			}, fallback)
			if !errors.Is(err, platformbifrost.ErrInvalidInput) {
				t.Fatalf("%s err = %v (msgs=%v), want ErrInvalidInput", tc.name, err, msgs)
			}
		})
	}
}

func TestR1_08_DefaultConfigTextAndTemplateAccepted(t *testing.T) {
	fallback := platformbifrost.ConfigDocument{
		GoogleBackendMode:      platformbifrost.GoogleBackendVertex,
		DefaultVertexProjectID: platformbifrost.DefaultVertexProjectID,
		DefaultVertexRegion:    platformbifrost.DefaultVertexRegion,
		ReloadMode:             platformbifrost.ReloadModeReloadOrRestart,
		Routing:                platformbifrost.DefaultRoutingPolicy(),
	}

	for _, mode := range []string{platformbifrost.GoogleBackendVertex, platformbifrost.GoogleBackendAIStudio} {
		raw := platformbifrost.DefaultConfigText(mode, platformbifrost.DefaultVertexProjectID, platformbifrost.DefaultVertexRegion, platformbifrost.DefaultRoutingPolicy())
		if _, msgs, err := platformbifrost.ValidateConfigDocument(platformbifrost.PutConfigInput{
			GoogleBackendMode: mode,
			ConfigText:        raw,
		}, fallback); err != nil {
			t.Fatalf("DefaultConfigText(%s) rejected: err=%v msgs=%v", mode, err, msgs)
		}
	}

	_, thisFile, _, _ := runtime.Caller(0)
	tmplPath := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", "..", "..", "deploy", "bifrost", "config.tmpl.json"))
	tmplBytes, err := os.ReadFile(tmplPath)
	if err != nil {
		t.Fatalf("read %s: %v", tmplPath, err)
	}
	if _, msgs, err := platformbifrost.ValidateConfigDocument(platformbifrost.PutConfigInput{
		ConfigText: string(tmplBytes),
	}, fallback); err != nil {
		t.Fatalf("deploy/bifrost/config.tmpl.json rejected: err=%v msgs=%v", err, msgs)
	}
}

func TestR1_09_UnknownHostedByRejected(t *testing.T) {
	if got := platformbifrost.ResolveCredentialSource(ports.HostedBy("unknown_mode")); got != "" {
		t.Fatalf("ResolveCredentialSource(unknown_mode) = %q, want empty", got)
	}
	if _, err := platformbifrost.EnforceUsageAttribution(ports.UsageRecord{
		HostedBy: ports.HostedBy("unknown_mode"),
	}); !errors.Is(err, platformbifrost.ErrInvalidInput) {
		t.Fatalf("EnforceUsageAttribution(unknown_mode) err = %v, want ErrInvalidInput", err)
	}
}

func TestR1_09_PlatformRunWithTenantMarkerRejected(t *testing.T) {
	if _, err := platformbifrost.EnforceUsageAttribution(ports.UsageRecord{
		HostedBy: ports.HostedByHugoCloud,
		Tags:     map[string]string{"credential_id": "cred_acme_1"},
	}); !errors.Is(err, platformbifrost.ErrCrossPlaneForbidden) {
		t.Fatalf("EnforceUsageAttribution(cloud+credential_id) err = %v, want ErrCrossPlaneForbidden", err)
	}
}

func TestR1_09_LocalRunWithBifrostPoolRejected(t *testing.T) {
	if _, err := platformbifrost.EnforceUsageAttribution(ports.UsageRecord{
		HostedBy: ports.HostedByLocal,
		Tags:     map[string]string{"bifrost_pool": "openai"},
	}); !errors.Is(err, platformbifrost.ErrCrossPlaneForbidden) {
		t.Fatalf("EnforceUsageAttribution(local+bifrost_pool) err = %v, want ErrCrossPlaneForbidden", err)
	}
}

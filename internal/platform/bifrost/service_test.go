// Package bifrost tests for CAP-PLAT-BIFROST-VERTEX.
package bifrost_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/billing/meter"
	platformsvc "github.com/hugo-ai/hugo/internal/platform"
	platformbifrost "github.com/hugo-ai/hugo/internal/platform/bifrost"
	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	"github.com/hugo-ai/hugo/internal/store/platformadmin"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
)

type fixedClock struct{ now time.Time }

func (f fixedClock) Now() time.Time { return f.now }
func (f fixedClock) After(d time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	ch <- f.now.Add(d)
	return ch
}

type stubVertexVerifier struct {
	status platformbifrost.VertexStatus
	err    error
	calls  atomic.Int32
}

func (s *stubVertexVerifier) VerifyVertex(_ context.Context, projectID, region string) (platformbifrost.VertexStatus, error) {
	s.calls.Add(1)
	st := s.status
	if st.ProjectID == "" {
		st.ProjectID = projectID
	}
	if st.Region == "" {
		st.Region = region
	}
	return st, s.err
}

func newTestStack(
	t *testing.T,
	sup platformbifrost.RuntimeSupervisor,
	vv platformbifrost.VertexVerifier,
) (*platformbifrost.Service, *platformadmin.Store, *bytes.Buffer) {
	t.Helper()

	ctx := context.Background()
	clk := fixedClock{now: time.Date(2026, 12, 12, 16, 0, 0, 0, time.UTC)}
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	dbPath := filepath.Join(t.TempDir(), "platform_bifrost_test.db")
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

	wrapper, err := vault.NewLocalKeyRing("kms-test-v1", map[string][]byte{
		"kms-test-v1": []byte("0123456789abcdef0123456789abcdef"),
	})
	if err != nil {
		t.Fatalf("NewLocalKeyRing: %v", err)
	}
	cipher, err := vault.NewEnvelopeCipher(wrapper)
	if err != nil {
		t.Fatalf("NewEnvelopeCipher: %v", err)
	}

	psvc, err := platformsvc.NewService(platformsvc.Config{
		Store:  paStore,
		Cipher: cipher,
		Clock:  clk,
		Logger: logger,
	})
	if err != nil {
		t.Fatalf("platform.NewService: %v", err)
	}

	svc, err := platformbifrost.NewService(platformbifrost.ServiceConfig{
		PlatformService:        psvc,
		Supervisor:             sup,
		VertexVerifier:         vv,
		DefaultBackendMode:     platformbifrost.GoogleBackendVertex,
		DefaultVertexProjectID: platformbifrost.DefaultVertexProjectID,
		DefaultVertexRegion:    platformbifrost.DefaultVertexRegion,
		DefaultReloadMode:      platformbifrost.ReloadModeReloadOrRestart,
		Clock:                  clk,
		Logger:                 logger,
	})
	if err != nil {
		t.Fatalf("bifrost.NewService: %v", err)
	}
	return svc, paStore, &logBuf
}

func TestAC1_GoogleVertexModeUsesADCVerifiesIAMWithoutStaticAPIKey(t *testing.T) {
	ctx := context.Background()
	vv := &stubVertexVerifier{
		status: platformbifrost.VertexStatus{
			ProjectID:  platformbifrost.DefaultVertexProjectID,
			Region:     platformbifrost.DefaultVertexRegion,
			APIEnabled: true,
			IAMReady:   true,
			AuthMode:   platformbifrost.AuthModeADC,
			Detail:     "aiplatform.googleapis.com enabled and ADC IAM verified on hugo-517401",
		},
	}

	svc, paStore, _ := newTestStack(t, nil, vv)

	st, err := svc.Status(ctx)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.GoogleBackendMode != platformbifrost.GoogleBackendVertex {
		t.Fatalf("GoogleBackendMode = %q, want %q", st.GoogleBackendMode, platformbifrost.GoogleBackendVertex)
	}
	if st.VertexProjectID != platformbifrost.DefaultVertexProjectID {
		t.Fatalf("VertexProjectID = %q, want %q", st.VertexProjectID, platformbifrost.DefaultVertexProjectID)
	}
	if !st.VertexAPIEnabled || !st.VertexIAMReady {
		t.Fatalf("expected VertexAPIEnabled & VertexIAMReady true, got api=%v iam=%v", st.VertexAPIEnabled, st.VertexIAMReady)
	}
	if st.Health != "ok" {
		t.Fatalf("Status.Health = %q, want ok", st.Health)
	}
	if st.CredentialSource != platformbifrost.CredentialSourcePlatformManaged {
		t.Fatalf("CredentialSource = %q, want platform_managed", st.CredentialSource)
	}

	// Connectivity probe for google pool in google_vertex mode requires zero static GEMINI_API_KEY.
	probe, err := svc.TestProvider(ctx, platformbifrost.ProviderGoogle)
	if err != nil {
		t.Fatalf("TestProvider(google): %v", err)
	}
	if !probe.OK || probe.Health != "ok" {
		t.Fatalf("expected healthy google_vertex probe without static API key, got %+v", probe)
	}
	if vv.calls.Load() < 2 {
		t.Fatalf("expected VertexVerifier called for Status and TestProvider, calls=%d", vv.calls.Load())
	}

	// Configuring google_vertex ADC binding requires zero secret_value and records immutable audit row.
	pool, err := svc.PutProviderSecret(ctx, platformbifrost.PutProviderSecretInput{
		Actor:             "platform-admin@hugo.test",
		ProviderID:        platformbifrost.ProviderGoogle,
		Plane:             platformbifrost.PlanePlatformManaged,
		GoogleBackendMode: platformbifrost.GoogleBackendVertex,
		VertexProjectID:   "hugo-517401",
		VertexRegion:      "us-central1",
		Reason:            "verify ADC Vertex binding",
	})
	if err != nil {
		t.Fatalf("PutProviderSecret(google_vertex): %v", err)
	}
	if pool.AuthMode != platformbifrost.AuthModeADC || pool.SecretID == "" || !strings.HasPrefix(pool.Fingerprint, "sha256:") || pool.AuditID == "" {
		t.Fatalf("unexpected google_vertex pool metadata: %+v", pool)
	}

	// When Vertex enablement/IAM check fails, status degrades fail-closed.
	vv.status.APIEnabled = false
	vv.status.IAMReady = false
	vv.err = platformbifrost.ErrVertexNotReady
	degraded, err := svc.Status(ctx)
	if err != nil {
		t.Fatalf("Status(degraded): %v", err)
	}
	if degraded.Health != "degraded" || degraded.VertexAPIEnabled || degraded.VertexIAMReady {
		t.Fatalf("expected degraded status when Vertex IAM fails, got %+v", degraded)
	}

	if _, err := paStore.Audit().VerifyChain(ctx); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
}

func TestAC2_GoogleAIStudioKeyRotationStoresMetadataOnlyAndReflectsHealth(t *testing.T) {
	ctx := context.Background()
	svc, paStore, logBuf := newTestStack(t, nil, nil)

	const secret1 = "AIzaSyTestRotationSentinelAlpha9911223344"
	const secret2 = "AIzaSyTestRotationSentinelBravo5566778899"

	pool1, err := svc.PutProviderSecret(ctx, platformbifrost.PutProviderSecretInput{
		Actor:             "platform-admin@hugo.test",
		ProviderID:        platformbifrost.ProviderGoogle,
		Plane:             platformbifrost.PlanePlatformManaged,
		GoogleBackendMode: platformbifrost.GoogleBackendAIStudio,
		SecretValue:       secret1,
		Reason:            "initial AI Studio key",
	})
	if err != nil {
		t.Fatalf("PutProviderSecret #1: %v", err)
	}
	if pool1.GoogleBackendMode != platformbifrost.GoogleBackendAIStudio || pool1.Version != "v1" || pool1.Health != "ok" {
		t.Fatalf("unexpected pool1: %+v", pool1)
	}
	if pool1.Fingerprint == "" || strings.Contains(pool1.Fingerprint, secret1) {
		t.Fatalf("invalid fingerprint: %q", pool1.Fingerprint)
	}

	// Rotate to v2 and verify Bifrost status reflects updated secret revision.
	pool2, err := svc.PutProviderSecret(ctx, platformbifrost.PutProviderSecretInput{
		Actor:             "platform-admin@hugo.test",
		ProviderID:        platformbifrost.ProviderGoogle,
		Plane:             platformbifrost.PlanePlatformManaged,
		GoogleBackendMode: platformbifrost.GoogleBackendAIStudio,
		SecretValue:       secret2,
		Reason:            "quarterly key rotation",
	})
	if err != nil {
		t.Fatalf("PutProviderSecret #2: %v", err)
	}
	if pool2.Version != "v2" || pool2.Fingerprint == pool1.Fingerprint || pool2.RotatedAt == nil {
		t.Fatalf("expected rotated v2 with new fingerprint and timestamp, got %+v", pool2)
	}

	st, err := svc.Status(ctx)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.GoogleBackendMode != platformbifrost.GoogleBackendAIStudio {
		t.Fatalf("Status.GoogleBackendMode = %q, want google_ai_studio", st.GoogleBackendMode)
	}
	if st.SecretRevisions[platformbifrost.ProviderGoogle] != "v2" {
		t.Fatalf("Status.SecretRevisions[google] = %q, want v2", st.SecretRevisions[platformbifrost.ProviderGoogle])
	}
	if st.Health != "ok" {
		t.Fatalf("Status.Health = %q, want ok", st.Health)
	}

	// Verify plaintext NEVER appears in JSON responses, provider list, logs, or audit rows.
	pools, err := svc.ListProviders(ctx)
	if err != nil {
		t.Fatalf("ListProviders: %v", err)
	}
	audits, err := paStore.Audit().List(ctx, 50)
	if err != nil {
		t.Fatalf("Audit.List: %v", err)
	}
	serialized, _ := json.Marshal(map[string]any{
		"pool1":  pool1,
		"pool2":  pool2,
		"status": st,
		"pools":  pools,
		"audits": audits,
	})
	allText := string(serialized) + "\n" + logBuf.String()
	for _, forbidden := range []string{secret1, secret2} {
		if strings.Contains(allText, forbidden) {
			t.Fatalf("plaintext secret %q leaked into responses, audit rows, or logs", forbidden)
		}
	}

	// Revoke google_ai_studio secret and confirm status degrades cleanly.
	revoked, err := svc.RevokeProviderSecret(ctx, platformbifrost.RevokeProviderSecretInput{
		Actor:      "platform-admin@hugo.test",
		ProviderID: platformbifrost.ProviderGoogle,
		Reason:     "incident revoke",
	})
	if err != nil {
		t.Fatalf("RevokeProviderSecret: %v", err)
	}
	if revoked.Health != "revoked" || revoked.Version != "revoked" {
		t.Fatalf("expected revoked provider pool, got %+v", revoked)
	}
	stAfterRevoke, err := svc.Status(ctx)
	if err != nil {
		t.Fatalf("Status after revoke: %v", err)
	}
	if stAfterRevoke.Health != "degraded" {
		t.Fatalf("expected degraded status after active AI Studio secret revoked, got %q", stAfterRevoke.Health)
	}

	if _, err := paStore.Audit().VerifyChain(ctx); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
}

func TestAC3_PlaneSeparationTenantBYOKVsPlatformManaged(t *testing.T) {
	ctx := context.Background()
	svc, paStore, _ := newTestStack(t, nil, nil)

	// 1. Platform Bifrost endpoints MUST refuse tenant_byok credentials and cross-plane fields.
	if _, err := svc.PutProviderSecret(ctx, platformbifrost.PutProviderSecretInput{
		Actor:            "platform-admin@hugo.test",
		ProviderID:       platformbifrost.ProviderOpenAI,
		Plane:            platformbifrost.CredentialSourceTenantBYOK,
		CredentialSource: platformbifrost.CredentialSourceTenantBYOK,
		SecretValue:      "sk-should-be-rejected-1234567890",
	}); !errors.Is(err, platformbifrost.ErrCrossPlaneForbidden) {
		t.Fatalf("PutProviderSecret(tenant_byok) err = %v, want ErrCrossPlaneForbidden", err)
	}

	if _, err := svc.PutConfig(ctx, platformbifrost.PutConfigInput{
		Actor:            "platform-admin@hugo.test",
		ConfigText:       `{"providers":{"openai":{"credential_source":"tenant_byok"}}}`,
		CredentialSource: platformbifrost.PlanePlatformManaged,
	}); !errors.Is(err, platformbifrost.ErrCrossPlaneForbidden) {
		t.Fatalf("PutConfig(tenant_byok in config_text) err = %v, want ErrCrossPlaneForbidden", err)
	}

	// Embedded plaintext secret keys in config_text must also be rejected.
	if _, err := svc.PutConfig(ctx, platformbifrost.PutConfigInput{
		Actor:      "platform-admin@hugo.test",
		ConfigText: `{"providers":{"openai":{"api_key":"sk-live-abcdef1234567890abcdef"}}}`,
	}); !errors.Is(err, platformbifrost.ErrInvalidInput) {
		t.Fatalf("PutConfig(embedded plaintext key) err = %v, want ErrInvalidInput", err)
	}

	// Confirm refusal audit rows were recorded on immutable audit chain.
	audits, err := paStore.Audit().List(ctx, 20)
	if err != nil {
		t.Fatalf("Audit.List: %v", err)
	}
	refusedCount := 0
	for _, a := range audits {
		if a.Outcome == "deny" {
			refusedCount++
		}
	}
	if refusedCount < 2 {
		t.Fatalf("expected >= 2 immutable refusal audit rows, got %d", refusedCount)
	}

	// 2. Metering & quota attribution separation via real internal/billing/meter.Meter:
	// BYOK-funded runs record credential_source=tenant_byok and consume ZERO platform quota/markup/credit;
	// platform-managed runs record credential_source=platform_managed and consume platform price_list + markup.
	clk := fixedClock{now: time.Date(2026, 12, 12, 16, 30, 0, 0, time.UTC)}
	billPath := filepath.Join(t.TempDir(), "billing_plane_test.db")
	billStore, err := storebilling.Open(ctx, storebilling.DialectSQLite, billPath)
	if err != nil {
		t.Fatalf("storebilling.Open: %v", err)
	}
	defer func() { _ = billStore.Close() }()
	if err := billStore.MigrateSQLite(ctx); err != nil {
		t.Fatalf("MigrateSQLite: %v", err)
	}
	if err := meter.ApplySQLiteSchema(ctx, billStore.DB()); err != nil {
		t.Fatalf("meter.ApplySQLiteSchema: %v", err)
	}

	m, err := meter.New(billStore, meter.WithClock(clk))
	if err != nil {
		t.Fatalf("meter.New: %v", err)
	}

	acctID := "01HUGOTESTACME000000000001"
	tCtx := ports.WithAccount(ctx, acctID)

	// Seed price_list entry with 15% markup (1500 bps) and credit balance $10.00 (10_000_000 micros).
	if err := m.UpsertPrice(ctx, ports.PriceEntry{
		Model:               "gemini-2.5-pro",
		SKUKind:             ports.UsageKindLLM,
		Provider:            "google",
		UnitKind:            ports.UsageUnitToken,
		InputPerMTokMicros:  1_000_000,
		OutputPerMTokMicros: 2_000_000,
		MarkupBPS:           1500,
		RateCardVersion:     "v1",
		Enabled:             true,
		EffectiveFrom:       clk.Now().Add(-time.Hour),
	}); err != nil {
		t.Fatalf("UpsertPrice: %v", err)
	}
	if err := billStore.CreditBalances().Put(tCtx, storebilling.CreditBalance{
		AccountID:     acctID,
		BalanceMicros: 10_000_000,
		UpdatedAt:     clk.Now(),
	}); err != nil {
		t.Fatalf("CreditBalances.Put: %v", err)
	}

	// Record a tenant BYOK run.
	byokRec, err := platformbifrost.EnforceUsageAttribution(ports.UsageRecord{
		IdempotencyKey: "run-byok-1",
		At:             clk.Now(),
		Kind:           ports.UsageKindLLM,
		CallKind:       ports.CallKindTurn,
		HostedBy:       ports.HostedByBYOK,
		Provider:       "google",
		Model:          "gemini-2.5-pro",
		RunID:          "run-byok-1",
		RootRunID:      "run-byok-1",
		Tokens:         ports.TokenCounts{InputTokens: 2000, OutputTokens: 1000},
		Outcome:        ports.UsageOutcomeOK,
	})
	if err != nil {
		t.Fatalf("EnforceUsageAttribution(BYOK): %v", err)
	}
	byokSaved, err := m.SettleInference(tCtx, 0, byokRec)
	if err != nil {
		t.Fatalf("SettleInference(BYOK): %v", err)
	}
	if byokSaved.Tags["credential_source"] != platformbifrost.CredentialSourceTenantBYOK {
		t.Fatalf("BYOK credential_source = %q, want %q", byokSaved.Tags["credential_source"], platformbifrost.CredentialSourceTenantBYOK)
	}
	if byokSaved.BilledCostMicros != 0 || byokSaved.MarkupMicros != 0 {
		t.Fatalf("BYOK run must not consume platform markup/billing, got billed=%d markup=%d", byokSaved.BilledCostMicros, byokSaved.MarkupMicros)
	}
	balAfterBYOK, err := billStore.CreditBalances().Get(tCtx, acctID)
	if err != nil {
		t.Fatalf("CreditBalances.Get after BYOK: %v", err)
	}
	if balAfterBYOK.BalanceMicros != 10_000_000 {
		t.Fatalf("BYOK run debited platform credit balance: got %d, want 10000000", balAfterBYOK.BalanceMicros)
	}

	// Cross-plane BYOK tagging with platform_managed or bifrost_pool MUST be rejected.
	if _, err := platformbifrost.EnforceUsageAttribution(ports.UsageRecord{
		HostedBy: ports.HostedByBYOK,
		Tags:     map[string]string{"credential_source": platformbifrost.CredentialSourcePlatformManaged},
	}); !errors.Is(err, platformbifrost.ErrCrossPlaneForbidden) {
		t.Fatalf("expected ErrCrossPlaneForbidden on mismatched BYOK credential_source, got %v", err)
	}
	if _, err := platformbifrost.EnforceUsageAttribution(ports.UsageRecord{
		HostedBy: ports.HostedByBYOK,
		Tags:     map[string]string{"bifrost_pool": "google"},
	}); !errors.Is(err, platformbifrost.ErrCrossPlaneForbidden) {
		t.Fatalf("expected ErrCrossPlaneForbidden when BYOK references platform bifrost_pool, got %v", err)
	}

	// Record a platform-managed Inference-as-a-Service run.
	platRec, err := platformbifrost.EnforceUsageAttribution(ports.UsageRecord{
		IdempotencyKey: "run-platform-1",
		At:             clk.Now(),
		Kind:           ports.UsageKindLLM,
		CallKind:       ports.CallKindTurn,
		HostedBy:       ports.HostedByHugoCloud,
		Provider:       "google",
		Model:          "gemini-2.5-pro",
		RunID:          "run-platform-1",
		RootRunID:      "run-platform-1",
		Tokens:         ports.TokenCounts{InputTokens: 2000, OutputTokens: 1000},
		Outcome:        ports.UsageOutcomeOK,
	})
	if err != nil {
		t.Fatalf("EnforceUsageAttribution(platform): %v", err)
	}
	platSaved, err := m.SettleInference(tCtx, 0, platRec)
	if err != nil {
		t.Fatalf("SettleInference(platform): %v", err)
	}
	if platSaved.Tags["credential_source"] != platformbifrost.CredentialSourcePlatformManaged {
		t.Fatalf("platform credential_source = %q, want %q", platSaved.Tags["credential_source"], platformbifrost.CredentialSourcePlatformManaged)
	}
	if platSaved.BilledCostMicros <= 0 || platSaved.MarkupMicros <= 0 {
		t.Fatalf("platform-managed run expected positive billed+markup cost, got billed=%d markup=%d", platSaved.BilledCostMicros, platSaved.MarkupMicros)
	}
	balAfterPlat, err := billStore.CreditBalances().Get(tCtx, acctID)
	if err != nil {
		t.Fatalf("CreditBalances.Get after platform run: %v", err)
	}
	if balAfterPlat.BalanceMicros != 10_000_000-platSaved.BilledCostMicros {
		t.Fatalf("platform run expected balance %d, got %d", 10_000_000-platSaved.BilledCostMicros, balAfterPlat.BalanceMicros)
	}
}

func TestAC4_BifrostConfigReloadFallbackSupervisedRestartAndMandatoryHealthz(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "bifrost-config.json")

	var (
		reloadCalls  atomic.Int32
		restartCalls atomic.Int32
		healthzCalls atomic.Int32
		healthzCode  atomic.Int32
	)
	healthzCode.Store(http.StatusOK)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reload":
			reloadCalls.Add(1)
			// Simulate Bifrost binary not supporting live hot-reload (HTTP 501).
			w.WriteHeader(http.StatusNotImplemented)
		case "/restart":
			restartCalls.Add(1)
			w.WriteHeader(http.StatusOK)
		case "/healthz":
			healthzCalls.Add(1)
			code := int(healthzCode.Load())
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(code)
			if code == http.StatusOK {
				_, _ = w.Write([]byte(`{"status":"ok","service":"hugo-bifrost"}`))
			} else {
				_, _ = w.Write([]byte(`{"status":"degraded","service":"hugo-bifrost"}`))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	sup := platformbifrost.NewHTTPSupervisor(platformbifrost.SupervisorConfig{
		ConfigFilePath:  cfgPath,
		ReloadURL:       srv.URL + "/reload",
		RestartURL:      srv.URL + "/restart",
		HealthzURL:      srv.URL + "/healthz",
		HealthzAttempts: 2,
		HealthzInterval: 5 * time.Millisecond,
	})

	svc, paStore, _ := newTestStack(t, sup, nil)

	// Persist a new config revision first.
	newCfg, err := svc.PutConfig(ctx, platformbifrost.PutConfigInput{
		Actor:                  "platform-admin@hugo.test",
		ConfigText:             `{"providers":{"vertex":{"project_id":"hugo-517401","region":"us-central1"}}}`,
		GoogleBackendMode:      platformbifrost.GoogleBackendVertex,
		DefaultVertexProjectID: "hugo-517401",
		DefaultVertexRegion:    "us-central1",
		ReloadMode:             platformbifrost.ReloadModeReloadOrRestart,
		Reason:                 "enable fallback circuit breaker",
	})
	if err != nil {
		t.Fatalf("PutConfig: %v", err)
	}
	if newCfg.Revision != "bf-r1" {
		t.Fatalf("newCfg.Revision = %q, want bf-r1", newCfg.Revision)
	}

	// Case 1: Reload returns 501 -> falls back to supervised restart -> /healthz 200 -> reports ok.
	st, err := svc.Reload(ctx, platformbifrost.LifecycleInput{
		Actor:  "platform-admin@hugo.test",
		Reason: "apply bf-r1",
	})
	if err != nil {
		t.Fatalf("Reload with restart fallback: %v", err)
	}
	if reloadCalls.Load() != 1 || restartCalls.Load() != 1 || healthzCalls.Load() < 1 {
		t.Fatalf("expected reload=1, restart=1, healthz>=1; got reload=%d restart=%d healthz=%d",
			reloadCalls.Load(), restartCalls.Load(), healthzCalls.Load())
	}
	if st.LastAction != "supervised_restart" || st.LastActionOutcome != "fallback_restart_ok" || !st.HealthzVerified || st.HealthzStatusCode != http.StatusOK {
		t.Fatalf("unexpected fallback restart status: %+v", st)
	}

	written, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("expected atomic config file at %s: %v", cfgPath, err)
	}
	if !strings.Contains(string(written), "hugo-517401") {
		t.Fatalf("unexpected written config: %s", string(written))
	}

	// Case 2: Post-action /healthz fails (HTTP 503) -> MUST fail closed with ErrHealthzFailed!
	healthzCode.Store(http.StatusServiceUnavailable)
	if _, err := svc.Reload(ctx, platformbifrost.LifecycleInput{
		Actor:  "platform-admin@hugo.test",
		Reason: "verify fail-closed healthz",
	}); !errors.Is(err, platformbifrost.ErrHealthzFailed) {
		t.Fatalf("Reload with failing /healthz err = %v, want ErrHealthzFailed", err)
	}

	// Direct Restart must also fail closed when /healthz is unhealthy.
	if _, err := svc.Restart(ctx, platformbifrost.LifecycleInput{
		Actor:  "platform-admin@hugo.test",
		Reason: "verify restart fail-closed",
	}); !errors.Is(err, platformbifrost.ErrHealthzFailed) {
		t.Fatalf("Restart with failing /healthz err = %v, want ErrHealthzFailed", err)
	}

	if _, err := paStore.Audit().VerifyChain(ctx); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
}

// Deliverable 5 for Ticket: VER-E2E-CORE (Acceptance Query Q6).
// E2E-05 Inference: keyless account chats streaming on HUGO Inference via
// auto-provisioned KMS-encrypted Bifrost virtual key, usage_ledger reconciles
// against Bifrost within 1 percent (<= 100 bps), and zero-balance account
// receives HTTP 402 insufficient_credit without calling Bifrost.
package core

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	semconv "go.opentelemetry.io/otel/semconv/v1.37.0"
	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	fakellm "github.com/hugo-ai/hugo/cmd/hugo-fakes/llm"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/billing/meter"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	inferbilling "github.com/hugo-ai/hugo/internal/cloud/inference/billing"
	inferproxy "github.com/hugo-ai/hugo/internal/cloud/inference/proxy"
	"github.com/hugo-ai/hugo/internal/cloud/inference/upstream"
	"github.com/hugo-ai/hugo/internal/httpx"
	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	enginefake "github.com/hugo-ai/hugo/pkg/ports/engine/fake"
	msfake "github.com/hugo-ai/hugo/pkg/ports/modelselect/fake"
)

func seedInferencePriceList(t *testing.T, db *gorm.DB) {
	t.Helper()
	err := db.Exec(`
		INSERT INTO price_list (
			model, input_per_mtok_micros, output_per_mtok_micros, embedding_per_mtok_micros,
			upstream_model, enabled, sku_kind, provider, unit_kind, markup_bps,
			rate_card_version, effective_from, aliases, cost_tier, supports_reasoning_effort, router_eligible
		) VALUES ('hugo/fast', 1000000, 2000000, 0, 'openai/fake-fast', 1, 'llm', 'openai', 'token', 0, 'v1', '2025-01-01T00:00:00Z', '["fast","default"]', 'economy', 0, 1)
	`).Error
	if err != nil {
		t.Fatalf("seed inference price_list: %v", err)
	}
}

func runInferenceScenario(t *testing.T) ScenarioEvidence {
	t.Helper()
	ctx := context.Background()
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	now := time.Date(2026, 12, 13, 14, 0, 0, 0, time.UTC)
	clk := corefakes.NewFakeClock(now)
	logger := newE2ELogger(io.Discard)

	dbPath := filepath.Join(t.TempDir(), "inference-e2e.db")
	coreSt, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: dbPath})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = coreSt.Close() })
	if err := coreSt.Migrate(ctx); err != nil {
		t.Fatalf("coreSt.Migrate: %v", err)
	}
	db := coreSt.DB()
	if err := inferproxy.ApplyCatalogSQLiteSchema(ctx, db); err != nil {
		t.Fatalf("ApplyCatalogSQLiteSchema: %v", err)
	}
	seedInferencePriceList(t, db)

	billStore, err := storebilling.New(storebilling.DialectSQLite, db, storebilling.WithClock(clk), storebilling.WithLogger(logger))
	if err != nil {
		t.Fatalf("storebilling.New: %v", err)
	}

	res := resource.NewWithAttributes(
		semconv.SchemaURL,
		semconv.ServiceName("hugo-cloud-api"),
		semconv.ServiceVersion(buildinfo.FullVersion()),
	)
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithResource(res), sdkmetric.WithReader(sdkmetric.NewManualReader()))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })
	instruments, err := telemetry.NewInstruments(mp.Meter("github.com/hugo-ai/hugo/tests/e2e/core"))
	if err != nil {
		t.Fatalf("telemetry.NewInstruments: %v", err)
	}

	m, err := meter.New(billStore,
		meter.WithClock(clk),
		meter.WithLogger(logger),
		meter.WithServiceName("hugo-cloud-api"),
		meter.WithInstruments(instruments),
		meter.WithDefaultMarkupBPS(0),
	)
	if err != nil {
		t.Fatalf("meter.New: %v", err)
	}

	// Funded acme balance ($10.00 = 10_000_000 micros); globex stays at $0.00 for 402 check.
	const initialAcmeBalance int64 = 10_000_000
	if err := billStore.BalanceLedger().Credit(acmeCtx, initialAcmeBalance); err != nil {
		t.Fatalf("credit acme balance: %v", err)
	}

	// Fake Bifrost gateway wrapping cmd/hugo-fakes/llm + virtual-key governance + /admin/usage totals.
	const (
		bifrostAdminKey   = "e2e-bifrost-admin-secret-9988"
		provisionedVK     = "vk-e2e-keyless-acme-001"
		inputTokens       = int64(250)
		outputTokens      = int64(150)
		expectedCostMicro = int64(250*1 + 150*2) // 550 micros at 1M/MTok in + 2M/MTok out
	)
	llmHandler := fakellm.NewHandler(&enginefake.Catalog{
		Models: []ports.ModelInfo{
			{ID: "fake-fast", DisplayName: "Fake Fast"},
			{ID: "openai/fake-fast", DisplayName: "OpenAI Fake Fast"},
		},
		Scripts: []enginefake.Script{{
			Name:  "keyless-e2e",
			Match: enginefake.ScriptMatch{Prompt: "keyless hugo inference"},
			Steps: []enginefake.ScriptStep{{
				Text:  "Keyless chat served via HUGO Inference.",
				Usage: &ports.TokenUsage{InputTokens: int(inputTokens), OutputTokens: int(outputTokens)},
			}},
		}},
	})

	var (
		bifrostHits      atomic.Int32
		lastVK           atomic.Value
		reportedUpMicros atomic.Int64
	)
	lastVK.Store("")
	wantBasic := "Basic " + base64.StdEncoding.EncodeToString([]byte(upstream.DefaultAdminUsername+":"+bifrostAdminKey))

	bifrostSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == upstream.DefaultGovernanceVirtualKeysPath:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"virtual_key": map[string]any{
					"id":    "vk_e2e_acme_1",
					"value": provisionedVK,
					"name":  "hugo-acct-acme",
				},
			})
			return
		case r.Method == http.MethodGet && r.URL.Path == "/admin/usage":
			if r.Header.Get("Authorization") != wantBasic {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{{
					"account_id":      acmeAccountID,
					"kind":            string(ports.UsageKindLLM),
					"upstream_micros": reportedUpMicros.Load(),
					"source":          "bifrost",
				}},
			})
			return
		default:
			bifrostHits.Add(1)
			lastVK.Store(r.Header.Get(upstream.DefaultVKHeader))
			llmHandler.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(bifrostSrv.Close)

	bifrostClient, err := upstream.NewBifrostClient(upstream.Config{
		BaseURL:     bifrostSrv.URL,
		VKHeader:    upstream.DefaultVKHeader,
		AdminKey:    bifrostAdminKey,
		Clock:       clk,
		Logger:      logger,
		ServiceName: "hugo-cloud-api",
	})
	if err != nil {
		t.Fatalf("NewBifrostClient: %v", err)
	}

	kek := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, kek); err != nil {
		t.Fatalf("rand kek: %v", err)
	}
	kw, err := upstream.NewStaticKMSWrapper(kek)
	if err != nil {
		t.Fatalf("NewStaticKMSWrapper: %v", err)
	}
	ciph, err := upstream.NewEnvelopeCipher(kw)
	if err != nil {
		t.Fatalf("NewEnvelopeCipher: %v", err)
	}
	vkm, err := upstream.NewVirtualKeyManager(upstream.VirtualKeyManagerConfig{
		Upstream:    bifrostClient,
		Repo:        billStore.VirtualKeys(),
		Cipher:      ciph,
		Clock:       clk,
		Logger:      logger,
		ServiceName: "hugo-cloud-api",
	})
	if err != nil {
		t.Fatalf("NewVirtualKeyManager: %v", err)
	}

	proxyHandler, err := inferproxy.New(inferproxy.Config{
		DB:               db,
		Dialect:          storebilling.DialectSQLite,
		Ledger:           billStore.BalanceLedger(),
		Meter:            m,
		Forwarder:        vkm,
		StageStore:       msfake.NewStagedPromptStore(clk),
		Limits:           inferproxy.LimitsConfig{Clock: clk},
		Instruments:      instruments,
		Logger:           logger,
		Clock:            clk,
		ServiceName:      "hugo-cloud-api",
		DefaultMarkupBPS: 0,
	})
	if err != nil {
		t.Fatalf("inferproxy.New: %v", err)
	}

	router := chi.NewRouter()
	router.Use(httpx.VersionHeaders)
	gen.HandlerFromMux(inferproxy.WrapServer(nil, proxyHandler), router)

	// Serve via httptest.Server injecting principal per header so acme & globex
	// both exercise real HTTP streaming and RFC 9457 Problem responses.
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		acctID := r.Header.Get("X-Test-Account-Id")
		userID := r.Header.Get("X-Test-User-Id")
		slug := r.Header.Get("X-Test-Account-Slug")
		p := enforcer.Principal{
			Subject:     enforcer.SubjectForUser(userID),
			UserID:      userID,
			AccountID:   acctID,
			AccountSlug: slug,
			AuthMethod:  "session",
		}
		rCtx := ports.WithAccount(enforcer.WithPrincipal(r.Context(), p), acctID)
		router.ServeHTTP(w, r.WithContext(rCtx))
	}))
	t.Cleanup(apiSrv.Close)

	steps := make([]ScenarioStep, 0, 3)

	// --- Step 1: Keyless acme account streams chat on HUGO Inference ---
	const inferRunID = "01J01NFER00000000000R0N001"
	chatBody, _ := json.Marshal(gen.CreateChatCompletionJSONRequestBody{
		"model":    "hugo/fast",
		"stream":   true,
		"messages": []map[string]any{{"role": "user", "content": "keyless hugo inference"}},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiSrv.URL+"/api/v1/inference/chat/completions", bytes.NewReader(chatBody))
	if err != nil {
		t.Fatalf("new streaming request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Test-Account-Id", acmeAccountID)
	req.Header.Set("X-Test-User-Id", acmeOwnerID)
	req.Header.Set("X-Test-Account-Slug", "acme")
	req.Header.Set(ports.HeaderUsageRun, inferRunID)
	req.Header.Set(ports.HeaderUsageBot, acmeAtlasBotID)

	resp, err := apiSrv.Client().Do(req)
	if err != nil {
		t.Fatalf("POST /api/v1/inference/chat/completions: %v", err)
	}
	if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		rawErr, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		t.Fatalf("inference stream status=%d ct=%q body=%s", resp.StatusCode, resp.Header.Get("Content-Type"), string(rawErr))
	}
	sawDone := false
	chunkCount := 0
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "data:") {
			chunkCount++
			if strings.TrimSpace(strings.TrimPrefix(line, "data:")) == "[DONE]" {
				sawDone = true
			}
		}
	}
	_ = resp.Body.Close()
	if !sawDone || chunkCount == 0 {
		t.Fatalf("incomplete SSE inference stream: chunks=%d sawDone=%v", chunkCount, sawDone)
	}
	if gotVK, _ := lastVK.Load().(string); gotVK != provisionedVK {
		t.Fatalf("upstream virtual key = %q, want %q", gotVK, provisionedVK)
	}
	vkRow, err := billStore.VirtualKeys().Get(acmeCtx, acmeAccountID)
	if err != nil || bytes.Contains(vkRow.Ciphertext, []byte(provisionedVK)) {
		t.Fatalf("virtual_keys storage invalid (must exist and never store plaintext): err=%v", err)
	}

	receipt, err := m.RunReceipt(acmeCtx, inferRunID)
	if err != nil || receipt.TotalEvents != 1 {
		t.Fatalf("RunReceipt: err=%v events=%d", err, receipt.TotalEvents)
	}
	if receipt.Items[0].BilledCostMicros != expectedCostMicro {
		t.Fatalf("billed_cost_micros = %d, want %d", receipt.Items[0].BilledCostMicros, expectedCostMicro)
	}
	bal, err := billStore.CreditBalances().Get(acmeCtx, acmeAccountID)
	if err != nil || bal.BalanceMicros != initialAcmeBalance-expectedCostMicro || bal.ReservedMicros != 0 {
		t.Fatalf("unexpected acme balance after debit: bal=%+v err=%v", bal, err)
	}
	steps = append(steps, ScenarioStep{
		Name:   "keyless_account_chats_on_hugo_inference",
		Passed: true,
		Detail: map[string]any{
			"chunks":             chunkCount,
			"billed_cost_micros": expectedCostMicro,
			"remaining_balance":  bal.BalanceMicros,
		},
	})

	// --- Step 2: Usage ledger reconciles with Bifrost within 1% (<= 100 bps) ---
	// Simulate 0.54% rounding variance (553 vs 550 micros -> ~54 bps <= 100 bps).
	reportedUpMicros.Store(expectedCostMicro + 3)
	reconBus := corefakes.NewMemoryBus(clk)
	reconSub, err := reconBus.Subscribe(ctx, inferbilling.TopicUsageReconciled)
	if err != nil {
		t.Fatalf("Subscribe(usage.reconciled): %v", err)
	}
	t.Cleanup(func() { _ = reconSub.Unsubscribe() })

	bifrostTotals := &inferbilling.BifrostTotalsClient{
		BaseURL:       bifrostSrv.URL,
		AdminUsername: upstream.DefaultAdminUsername,
		AdminKey:      bifrostAdminKey,
		HTTPClient:    bifrostSrv.Client(),
	}
	reconciler, err := inferbilling.NewReconciler(inferbilling.ReconcileConfig{
		Store:       billStore,
		Meter:       m,
		Fetcher:     bifrostTotals,
		Bus:         reconBus,
		Instruments: instruments,
		Clock:       clk,
		Logger:      logger,
	})
	if err != nil {
		t.Fatalf("NewReconciler: %v", err)
	}
	periodStart := now.Add(-time.Hour)
	periodEnd := now.Add(time.Hour)
	report, err := reconciler.ReconcileWindow(ctx, periodStart, periodEnd, true)
	if err != nil {
		t.Fatalf("ReconcileWindow: %v", err)
	}
	if len(report.Results) != 1 || report.AlertsRaised != 0 {
		t.Fatalf("unexpected reconciliation report: results=%d alerts=%d report=%+v", len(report.Results), report.AlertsRaised, report)
	}
	res0 := report.Results[0]
	if res0.LedgerMicros != expectedCostMicro || res0.DriftBPS > 100 || res0.AlertRaised {
		t.Fatalf("ledger vs Bifrost drift exceeded 1%%: %+v", res0)
	}
	select {
	case <-reconSub.Messages():
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for usage.reconciled bus event")
	}

	// Negative control: >1% drift raises alert cleanly.
	reportedUpMicros.Store(expectedCostMicro + 50) // ~8.3% drift -> alert
	badReport, err := reconciler.ReconcileWindow(ctx, periodStart, periodEnd, true)
	if err != nil || badReport.AlertsRaised != 1 || !badReport.Results[0].AlertRaised {
		t.Fatalf("expected >1%% drift alert, got err=%v report=%+v", err, badReport)
	}
	steps = append(steps, ScenarioStep{
		Name:   "ledger_matches_bifrost_within_1_percent",
		Passed: true,
		Detail: map[string]any{"ledger_micros": res0.LedgerMicros, "upstream_micros": res0.UpstreamMicros, "drift_bps": res0.DriftBPS},
	})

	// --- Step 3: Zero-balance globex account gets 402 insufficient_credit & Bifrost not called ---
	hitsBefore := bifrostHits.Load()
	zeroBody, _ := json.Marshal(gen.CreateChatCompletionJSONRequestBody{
		"model":    "hugo/fast",
		"messages": []map[string]any{{"role": "user", "content": "keyless hugo inference"}},
	})
	zeroReq, err := http.NewRequestWithContext(ctx, http.MethodPost, apiSrv.URL+"/api/v1/inference/chat/completions", bytes.NewReader(zeroBody))
	if err != nil {
		t.Fatalf("new zero-balance request: %v", err)
	}
	zeroReq.Header.Set("Content-Type", "application/json")
	zeroReq.Header.Set("X-Test-Account-Id", globexAccountID)
	zeroReq.Header.Set("X-Test-User-Id", globexOwnerID)
	zeroReq.Header.Set("X-Test-Account-Slug", "globex")

	zeroResp, err := apiSrv.Client().Do(zeroReq)
	if err != nil {
		t.Fatalf("zero-balance inference request: %v", err)
	}
	rawZero, _ := io.ReadAll(zeroResp.Body)
	_ = zeroResp.Body.Close()
	if zeroResp.StatusCode != http.StatusPaymentRequired {
		t.Fatalf("zero-balance status = %d, want 402; body=%s", zeroResp.StatusCode, string(rawZero))
	}
	var prob httpx.Problem
	if err := json.Unmarshal(rawZero, &prob); err != nil || prob.Code != "insufficient_credit" {
		t.Fatalf("zero-balance problem = %+v (err=%v), want code=insufficient_credit", prob, err)
	}
	if hitsAfter := bifrostHits.Load(); hitsAfter != hitsBefore {
		t.Fatalf("Bifrost was called on 402 insufficient_credit: hits %d -> %d", hitsBefore, hitsAfter)
	}
	steps = append(steps, ScenarioStep{
		Name:   "zero_balance_returns_402_without_calling_bifrost",
		Passed: true,
		Detail: map[string]any{"account_id": globexAccountID, "status": zeroResp.StatusCode, "code": prob.Code, "bifrost_delta": bifrostHits.Load() - hitsBefore},
	})

	return ScenarioEvidence{
		AccountID: acmeAccountID,
		Persona:   acmeOwnerEmail,
		Passed:    true,
		Steps:     steps,
	}
}

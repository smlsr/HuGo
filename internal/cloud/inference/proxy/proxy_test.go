package proxy_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/resource"
	semconv "go.opentelemetry.io/otel/semconv/v1.37.0"
	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	fakellm "github.com/hugo-ai/hugo/cmd/hugo-fakes/llm"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/billing/meter"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	inferproxy "github.com/hugo-ai/hugo/internal/cloud/inference/proxy"
	"github.com/hugo-ai/hugo/internal/cloud/inference/upstream"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	enginefake "github.com/hugo-ai/hugo/pkg/ports/engine/fake"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
	msfake "github.com/hugo-ai/hugo/pkg/ports/modelselect/fake"
)

const (
	testAcctAcme  = "01J000000000000000000ACME1"
	testAcctOther = "01J000000000000000000G1BX2"
	testUserOwner = "01J000000000000000000WNER1"
	testBotAtlas  = "01J000000000000000000AT1S1"
	testConvID    = "01J000000000000000000C0NV1"
	testRunID     = "01J000000000000000000R1N01"
	testRootRunID = "01J000000000000000000R00T1"
)

type testClock struct {
	mu sync.RWMutex
	t  time.Time
}

func newTestClock(t time.Time) *testClock { return &testClock{t: t} }

func (c *testClock) Now() time.Time {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.t
}

func (c *testClock) After(d time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	ch <- c.Now().Add(d)
	return ch
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type testFixture struct {
	t           *testing.T
	db          *gorm.DB
	billStore   *storebilling.Store
	meter       *meter.Meter
	clock       *testClock
	router      chi.Router
	handler     *inferproxy.Handler
	bifrostHits *atomic.Int32
	lastVKSeen  *atomic.Value
	logBuf      *syncBuffer
	metricRead  *sdkmetric.ManualReader
	stageStore  *msfake.StagedPromptStore
	enforcer    *enforcer.Enforcer
	refusals    *enforcer.MemoryAuditRecorder
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type fixtureOpts struct {
	upstreamHandler http.Handler
	limits          inferproxy.LimitsConfig
	drainTimeout    time.Duration
	useCasbin       bool
	initialBalance  int64
	orgAccess       inferproxy.OrgAccessEvaluator
}

func newTestFixture(t *testing.T, opts fixtureOpts) *testFixture {
	t.Helper()

	ctx := context.Background()
	clk := newTestClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))

	dbPath := filepath.Join(t.TempDir(), "proxy_test.db")
	coreSt, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
	})
	if err != nil {
		t.Fatalf("open corestore sqlite: %v", err)
	}
	t.Cleanup(func() { _ = coreSt.Close() })
	if err := coreSt.Migrate(ctx); err != nil {
		t.Fatalf("migrate corestore sqlite: %v", err)
	}

	db := coreSt.DB()
	if err := inferproxy.ApplyCatalogSQLiteSchema(ctx, db); err != nil {
		t.Fatalf("apply catalog sqlite schema: %v", err)
	}

	// Seed price_list rows covering hugo/fast, hugo/smart, xai/grok-4,
	// xai/grok-3-mini, hugo/embed, and one disabled model.
	seedPriceRows(t, db)

	logBuf := &syncBuffer{}
	slogger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	billStore, err := storebilling.New(storebilling.DialectSQLite, db,
		storebilling.WithClock(clk),
		storebilling.WithLogger(slogger),
	)
	if err != nil {
		t.Fatalf("new billing store: %v", err)
	}

	res := resource.NewWithAttributes(
		semconv.SchemaURL,
		semconv.ServiceName("hugo-cloud-api"),
		semconv.ServiceVersion(buildinfo.FullVersion()),
	)
	metricReader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(
		sdkmetric.WithResource(res),
		sdkmetric.WithReader(metricReader),
	)
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })

	instruments, err := telemetry.NewInstruments(mp.Meter("github.com/hugo-ai/hugo/internal/cloud/inference/proxy"))
	if err != nil {
		t.Fatalf("new instruments: %v", err)
	}

	m, err := meter.New(billStore,
		meter.WithClock(clk),
		meter.WithLogger(slogger),
		meter.WithServiceName("hugo-cloud-api"),
		meter.WithInstruments(instruments),
		meter.WithDefaultMarkupBPS(0),
	)
	if err != nil {
		t.Fatalf("new meter: %v", err)
	}

	if opts.initialBalance > 0 {
		acctCtx := ports.WithAccount(ctx, testAcctAcme)
		if err := billStore.BalanceLedger().Credit(acctCtx, opts.initialBalance); err != nil {
			t.Fatalf("credit acme account: %v", err)
		}
	}

	var bifrostHits atomic.Int32
	var lastVKSeen atomic.Value
	lastVKSeen.Store("")

	llmBackend := opts.upstreamHandler
	if llmBackend == nil {
		cat := &enginefake.Catalog{
			Models: []ports.ModelInfo{
				{ID: "fake-fast", DisplayName: "Fake Fast"},
				{ID: "openai/fake-fast", DisplayName: "OpenAI Fake Fast"},
			},
			Scripts: []enginefake.Script{
				{
					Name: "hello-ac1",
					Match: enginefake.ScriptMatch{
						Prompt: "hello ac1",
					},
					Steps: []enginefake.ScriptStep{
						{
							Text: "Hello from HUGO Inference!",
							Usage: &ports.TokenUsage{
								InputTokens:  12,
								OutputTokens: 7,
							},
						},
					},
				},
			},
		}
		llmBackend = fakellm.NewHandler(cat)
	}

	var vkSeq atomic.Int32
	bifrostSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == upstream.DefaultGovernanceVirtualKeysPath {
			seq := vkSeq.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"virtual_key": map[string]any{
					"id":    "vk_id_" + string(rune('0'+seq)),
					"value": "vk-secret-canary-445566",
					"name":  "hugo-acct-test",
				},
			})
			return
		}
		bifrostHits.Add(1)
		lastVKSeen.Store(r.Header.Get(upstream.DefaultVKHeader))
		llmBackend.ServeHTTP(w, r)
	}))
	t.Cleanup(bifrostSrv.Close)

	bifrostClient, err := upstream.NewBifrostClient(upstream.Config{
		BaseURL:     bifrostSrv.URL,
		VKHeader:    upstream.DefaultVKHeader,
		AdminKey:    "test-admin-pass",
		Clock:       clk,
		Logger:      slogger,
		ServiceName: "hugo-cloud-api",
	})
	if err != nil {
		t.Fatalf("new bifrost client: %v", err)
	}

	kek := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, kek); err != nil {
		t.Fatalf("rand kek: %v", err)
	}
	kw, err := upstream.NewStaticKMSWrapper(kek)
	if err != nil {
		t.Fatalf("new static kms wrapper: %v", err)
	}
	ciph, err := upstream.NewEnvelopeCipher(kw)
	if err != nil {
		t.Fatalf("new envelope cipher: %v", err)
	}
	vkm, err := upstream.NewVirtualKeyManager(upstream.VirtualKeyManagerConfig{
		Upstream:    bifrostClient,
		Repo:        billStore.VirtualKeys(),
		Cipher:      ciph,
		Clock:       clk,
		Logger:      slogger,
		ServiceName: "hugo-cloud-api",
	})
	if err != nil {
		t.Fatalf("new vkm: %v", err)
	}

	var enf *enforcer.Enforcer
	if opts.useCasbin {
		enf = newRealCasbinEnforcer(t, coreSt, clk, slogger, testAcctAcme)
	}
	refusals := enforcer.NewMemoryAuditRecorder()
	stageStore := msfake.NewStagedPromptStore(clk)

	limCfg := opts.limits
	if limCfg.Clock == nil {
		limCfg.Clock = clk
	}

	h, err := inferproxy.New(inferproxy.Config{
		DB:                     db,
		Dialect:                storebilling.DialectSQLite,
		Ledger:                 billStore.BalanceLedger(),
		Meter:                  m,
		Forwarder:              vkm,
		StageStore:             stageStore,
		Enforcer:               enf,
		AuditRecorder:          refusals,
		Limits:                 limCfg,
		Instruments:            instruments,
		Logger:                 slogger,
		Clock:                  clk,
		ServiceName:            "hugo-cloud-api",
		DefaultMarkupBPS:       0,
		DisconnectDrainTimeout: opts.drainTimeout,
		OrgAccess:              opts.orgAccess,
	})
	if err != nil {
		t.Fatalf("new proxy handler: %v", err)
	}

	r := chi.NewRouter()
	r.Use(httpx.VersionHeaders)
	gen.HandlerFromMux(inferproxy.WrapServer(nil, h), r)

	return &testFixture{
		t:           t,
		db:          db,
		billStore:   billStore,
		meter:       m,
		clock:       clk,
		router:      r,
		handler:     h,
		bifrostHits: &bifrostHits,
		lastVKSeen:  &lastVKSeen,
		logBuf:      logBuf,
		metricRead:  metricReader,
		stageStore:  stageStore,
		enforcer:    enf,
		refusals:    refusals,
	}
}

func seedPriceRows(t *testing.T, db *gorm.DB) {
	t.Helper()
	rows := []struct {
		model         string
		upstream      string
		inMicros      int64
		outMicros     int64
		embedMicros   int64
		enabled       int
		skuKind       string
		provider      string
		aliases       string
		costTier      string
		reasoning     int
		routerElig    int
		effectiveFrom string
	}{
		{"hugo/fast", "openai/fake-fast", 1_000_000, 2_000_000, 0, 1, "llm", "openai", `["fast","default"]`, "economy", 0, 1, "2025-01-01T00:00:00Z"},
		{"hugo/smart", "openai/fake-smart", 3_000_000, 9_000_000, 0, 1, "llm", "openai", `["smart"]`, "flagship", 1, 1, "2025-01-01T00:00:00Z"},
		{"hugo/embed", "openai/text-embedding-3-small", 0, 0, 500_000, 1, "embedding", "openai", `["embed"]`, "economy", 0, 0, "2025-01-01T00:00:00Z"},
		{"xai/grok-4", "xai/grok-4", 3_000_000, 15_000_000, 0, 1, "llm", "xai", `["grok-4"]`, "flagship", 0, 1, "2025-01-01T00:00:00Z"},
		{"xai/grok-3-mini", "xai/grok-3-mini", 300_000, 500_000, 0, 1, "llm", "xai", `["grok-3-mini"]`, "economy", 1, 1, "2025-01-01T00:00:00Z"},
		{"openai/disabled-model", "openai/disabled-model", 500_000, 1_000_000, 0, 0, "llm", "openai", `[]`, "standard", 0, 0, "2025-01-01T00:00:00Z"},
	}
	for _, r := range rows {
		err := db.Exec(`
			INSERT INTO price_list (
				model, input_per_mtok_micros, output_per_mtok_micros, embedding_per_mtok_micros,
				upstream_model, enabled, sku_kind, provider, unit_kind, markup_bps,
				rate_card_version, effective_from, aliases, cost_tier, supports_reasoning_effort, router_eligible
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'token', 0, 'v1', ?, ?, ?, ?, ?)
		`, r.model, r.inMicros, r.outMicros, r.embedMicros,
			r.upstream, r.enabled, r.skuKind, r.provider,
			r.effectiveFrom, r.aliases, r.costTier, r.reasoning, r.routerElig).Error
		if err != nil {
			t.Fatalf("seed price_list %s: %v", r.model, err)
		}
	}
}

func newRealCasbinEnforcer(t *testing.T, coreSt *corestore.Store, clk ports.Clock, l *slog.Logger, accountID string) *enforcer.Enforcer {
	t.Helper()
	ctx := context.Background()
	if _, err := authzload.NewLoader(coreSt, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("load default casbin policy: %v", err)
	}
	enf, err := enforcer.New(enforcer.Config{
		DB:     coreSt.DB(),
		Logger: l,
		Clock:  clk,
	})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	dom := enforcer.DomainForAccount(accountID)
	bindings := [][2]string{
		{"user:owner", "role:owner"},
		{"user:admin", "role:admin"},
		{"user:member", "role:member"},
		{"user:viewer", "role:viewer"},
		{"user:approver", "role:approver"},
		{"user:operator", "role:operator"},
		{"key:acme-member", "role:member"},
	}
	for _, b := range bindings {
		if _, err := enf.AddGroupingPolicy(ctx, b[0], b[1], dom); err != nil {
			t.Fatalf("add grouping policy %v: %v", b, err)
		}
	}
	return enf
}

func withPrincipal(r *http.Request, p enforcer.Principal) *http.Request {
	ctx := enforcer.WithPrincipal(r.Context(), p)
	ctx = ports.WithAccount(ctx, p.AccountID)
	return r.WithContext(ctx)
}

func ownerPrincipal() enforcer.Principal {
	return enforcer.Principal{
		Subject:     "user:owner",
		UserID:      testUserOwner,
		AccountID:   testAcctAcme,
		AccountSlug: "acme",
		AuthMethod:  "session",
	}
}

// TestAC1_StreamingChatCompletionUsageLedgerAndBalanceDebit verifies AC1:
// streaming POST /api/v1/inference/chat/completions forwards the first chunk in
// < 100 ms, writes one usage_ledger row with 12 in / 7 out tokens, debits
// credit_balances accurately, and releases the reservation.
func TestAC1_StreamingChatCompletionUsageLedgerAndBalanceDebit(t *testing.T) {
	const initialBalance int64 = 10_000_000
	fx := newTestFixture(t, fixtureOpts{initialBalance: initialBalance})

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fx.router.ServeHTTP(w, withPrincipal(r, ownerPrincipal()))
	}))
	defer ts.Close()

	body := map[string]any{
		"model":  "hugo/fast",
		"stream": true,
		"messages": []map[string]any{
			{"role": "user", "content": "hello ac1"},
		},
	}
	rawBody, _ := json.Marshal(body)

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, ts.URL+"/api/v1/inference/chat/completions", bytes.NewReader(rawBody))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(ports.HeaderUsageRun, testRunID)
	req.Header.Set(ports.HeaderUsageBot, testBotAtlas)

	start := time.Now()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do streaming request: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, want 200; body=%s", resp.StatusCode, string(b))
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("Content-Type = %q, want text/event-stream", ct)
	}
	if ver := resp.Header.Get(buildinfo.HeaderVersion); ver != buildinfo.FullVersion() {
		t.Fatalf("X-Hugo-Version = %q, want %q", ver, buildinfo.FullVersion())
	}

	scanner := bufio.NewScanner(resp.Body)
	var (
		firstChunkLatency time.Duration
		sawFirstData      bool
		sawDone           bool
		chunks            []string
	)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data:") {
			if !sawFirstData {
				firstChunkLatency = time.Since(start)
				sawFirstData = true
			}
			chunks = append(chunks, line)
			if strings.TrimSpace(strings.TrimPrefix(line, "data:")) == "[DONE]" {
				sawDone = true
			}
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan SSE stream: %v", err)
	}
	if !sawFirstData || !sawDone {
		t.Fatalf("incomplete SSE stream: sawFirstData=%v sawDone=%v chunks=%d", sawFirstData, sawDone, len(chunks))
	}
	if firstChunkLatency >= 100*time.Millisecond {
		t.Fatalf("first SSE chunk latency = %v, want < 100ms", firstChunkLatency)
	}

	if gotVK, _ := fx.lastVKSeen.Load().(string); gotVK != "vk-secret-canary-445566" {
		t.Fatalf("upstream x-bf-vk = %q, want provisioned virtual key", gotVK)
	}
	acctCtx := ports.WithAccount(context.Background(), testAcctAcme)
	vkRow, err := fx.billStore.VirtualKeys().Get(acctCtx, testAcctAcme)
	if err != nil {
		t.Fatalf("virtual_keys row missing: %v", err)
	}
	if bytes.Contains(vkRow.Ciphertext, []byte("vk-secret-canary-445566")) {
		t.Fatalf("virtual_keys ciphertext contains plaintext secret!")
	}

	// Price for hugo/fast: 1_000_000 micros/MTok in (1 micro/tok), 2_000_000 micros/MTok out (2 micros/tok).
	// 12 * 1 + 7 * 2 = 26 micros.
	const wantCostMicros int64 = 26
	receipt, err := fx.meter.RunReceipt(acctCtx, testRunID)
	if err != nil {
		t.Fatalf("RunReceipt: %v", err)
	}
	if receipt.TotalEvents != 1 {
		t.Fatalf("usage_ledger event count = %d, want 1", receipt.TotalEvents)
	}
	item := receipt.Items[0]
	if item.Tokens.InputTokens != 12 || item.Tokens.OutputTokens != 7 {
		t.Fatalf("tokens = (in=%d, out=%d), want (12, 7)", item.Tokens.InputTokens, item.Tokens.OutputTokens)
	}
	if item.BilledCostMicros != wantCostMicros {
		t.Fatalf("billed_cost_micros = %d, want %d", item.BilledCostMicros, wantCostMicros)
	}
	if item.HostedBy != ports.HostedByHugoCloud {
		t.Fatalf("hosted_by = %q, want hugo_cloud", item.HostedBy)
	}
	if item.Outcome != ports.UsageOutcomeOK {
		t.Fatalf("outcome = %q, want ok", item.Outcome)
	}

	bal, err := fx.billStore.CreditBalances().Get(acctCtx, testAcctAcme)
	if err != nil {
		t.Fatalf("get balance: %v", err)
	}
	if bal.BalanceMicros != initialBalance-wantCostMicros {
		t.Fatalf("balance_micros = %d, want %d", bal.BalanceMicros, initialBalance-wantCostMicros)
	}
	if bal.ReservedMicros != 0 {
		t.Fatalf("reserved_micros = %d, want 0", bal.ReservedMicros)
	}
}

// TestAC2_ZeroBalanceAndBudgetExceededReturn402WithoutCallingBifrost verifies AC2:
// zero balance returns 402 insufficient_credit and exceeded monthly hard-stop
// budget returns 402 budget_exceeded without ever calling Bifrost.
func TestAC2_ZeroBalanceAndBudgetExceededReturn402WithoutCallingBifrost(t *testing.T) {
	t.Run("zero_balance_402_insufficient_credit", func(t *testing.T) {
		fx := newTestFixture(t, fixtureOpts{initialBalance: 0})

		reqBody := `{"model":"hugo/fast","messages":[{"role":"user","content":"hello ac1"}]}`
		req := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", strings.NewReader(reqBody)), ownerPrincipal())
		req.Header.Set("Content-Type", "application/json")

		rec := httptest.NewRecorder()
		fx.router.ServeHTTP(rec, req)

		if rec.Code != http.StatusPaymentRequired {
			t.Fatalf("status = %d, want 402; body=%s", rec.Code, rec.Body.String())
		}
		var prob httpx.Problem
		if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
			t.Fatalf("decode problem: %v", err)
		}
		if prob.Code != "insufficient_credit" {
			t.Fatalf("problem.code = %q, want insufficient_credit", prob.Code)
		}
		if hits := fx.bifrostHits.Load(); hits != 0 {
			t.Fatalf("bifrost call count = %d, want 0", hits)
		}
	})

	t.Run("budget_hard_stop_402_budget_exceeded", func(t *testing.T) {
		fx := newTestFixture(t, fixtureOpts{initialBalance: 10_000_000})

		acctCtx := ports.WithAccount(context.Background(), testAcctAcme)
		_, err := fx.meter.Budgets().PutIfVersion(acctCtx, ports.UsageBudget{
			AccountID:          testAcctAcme,
			MonthlyLimitMicros: 5,
			AlertThresholdPct:  80,
			HardStopEnabled:    true,
		}, 0)
		if err != nil {
			t.Fatalf("put usage budget: %v", err)
		}

		reqBody := `{"model":"hugo/fast","max_tokens":512,"messages":[{"role":"user","content":"hello ac1"}]}`
		req := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", strings.NewReader(reqBody)), ownerPrincipal())
		req.Header.Set("Content-Type", "application/json")

		rec := httptest.NewRecorder()
		fx.router.ServeHTTP(rec, req)

		if rec.Code != http.StatusPaymentRequired {
			t.Fatalf("status = %d, want 402; body=%s", rec.Code, rec.Body.String())
		}
		var prob httpx.Problem
		if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
			t.Fatalf("decode problem: %v", err)
		}
		if prob.Code != "budget_exceeded" {
			t.Fatalf("problem.code = %q, want budget_exceeded", prob.Code)
		}
		if hits := fx.bifrostHits.Load(); hits != 0 {
			t.Fatalf("bifrost call count = %d, want 0", hits)
		}
		bal, err := fx.billStore.CreditBalances().Get(acctCtx, testAcctAcme)
		if err != nil {
			t.Fatalf("get balance: %v", err)
		}
		if bal.ReservedMicros != 0 {
			t.Fatalf("reserved_micros = %d, want 0", bal.ReservedMicros)
		}
	})
}

// TestAC3_ClientDisconnectMidStreamSettlesUsageAndReleasesReservation verifies AC3:
// when a streaming client disconnects mid-stream, once upstream ends the usage
// so far is settled via context.WithoutCancel and the remainder of the credit
// reservation is released (reserved_micros == 0).
func TestAC3_ClientDisconnectMidStreamSettlesUsageAndReleasesReservation(t *testing.T) {
	t.Run("disconnect_mid_stream_settles_partial_usage", func(t *testing.T) {
		const initialBalance int64 = 10_000_000
		firstChunkSent := make(chan struct{})
		releaseFinalChunk := make(chan struct{})
		settlementDone := make(chan struct{})

		slowUpstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			fl, _ := w.(http.Flusher)

			_, _ = io.WriteString(w, "data: {\"id\":\"chatcmpl_disc_1\",\"object\":\"chat.completion.chunk\",\"model\":\"openai/fake-fast\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"Part 1\"},\"finish_reason\":null}]}\n\n")
			if fl != nil {
				fl.Flush()
			}
			close(firstChunkSent)

			select {
			case <-releaseFinalChunk:
			case <-time.After(3 * time.Second):
			}
			_, _ = io.WriteString(w, "data: {\"id\":\"chatcmpl_disc_1\",\"object\":\"chat.completion.chunk\",\"model\":\"openai/fake-fast\",\"choices\":[],\"usage\":{\"prompt_tokens\":12,\"completion_tokens\":4,\"total_tokens\":16}}\n\n")
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			if fl != nil {
				fl.Flush()
			}
		})

		fx := newTestFixture(t, fixtureOpts{
			upstreamHandler: slowUpstream,
			initialBalance:  initialBalance,
			drainTimeout:    2 * time.Second,
		})

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer close(settlementDone)
			fx.router.ServeHTTP(w, withPrincipal(r, ownerPrincipal()))
		}))
		defer ts.Close()

		reqCtx, cancelClient := context.WithCancel(context.Background())
		reqBody := `{"model":"hugo/fast","stream":true,"max_tokens":1000,"messages":[{"role":"user","content":"stream then disconnect"}]}`
		req, _ := http.NewRequestWithContext(reqCtx, http.MethodPost, ts.URL+"/api/v1/inference/chat/completions", strings.NewReader(reqBody))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(ports.HeaderUsageRun, testRunID)

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("do request: %v", err)
		}

		scanner := bufio.NewScanner(resp.Body)
		if !scanner.Scan() {
			t.Fatalf("expected first SSE chunk before disconnect: err=%v", scanner.Err())
		}
		<-firstChunkSent
		cancelClient()
		_ = resp.Body.Close()

		time.Sleep(30 * time.Millisecond)
		close(releaseFinalChunk)

		select {
		case <-settlementDone:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for server-side settlement after client disconnect")
		}

		acctCtx := ports.WithAccount(context.Background(), testAcctAcme)
		receipt, err := fx.meter.RunReceipt(acctCtx, testRunID)
		if err != nil {
			t.Fatalf("RunReceipt: %v", err)
		}
		if receipt.TotalEvents != 1 {
			t.Fatalf("usage_ledger event count = %d, want 1", receipt.TotalEvents)
		}
		item := receipt.Items[0]
		if item.Tokens.InputTokens != 12 || item.Tokens.OutputTokens != 4 {
			t.Fatalf("tokens = (in=%d, out=%d), want (12, 4)", item.Tokens.InputTokens, item.Tokens.OutputTokens)
		}
		if item.Outcome != ports.UsageOutcomeCancelled {
			t.Fatalf("outcome = %q, want cancelled", item.Outcome)
		}
		const wantCost int64 = 20
		if item.BilledCostMicros != wantCost {
			t.Fatalf("billed_cost_micros = %d, want %d", item.BilledCostMicros, wantCost)
		}

		bal, err := fx.billStore.CreditBalances().Get(acctCtx, testAcctAcme)
		if err != nil {
			t.Fatalf("get balance: %v", err)
		}
		if bal.BalanceMicros != initialBalance-wantCost {
			t.Fatalf("balance_micros = %d, want %d", bal.BalanceMicros, initialBalance-wantCost)
		}
		if bal.ReservedMicros != 0 {
			t.Fatalf("reserved_micros = %d, want 0 (rest of reservation must be released)", bal.ReservedMicros)
		}
	})

	t.Run("stalled_upstream_on_disconnect_releases_reservation", func(t *testing.T) {
		const initialBalance int64 = 5_000_000
		settlementDone := make(chan struct{})

		stalledUpstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			fl, _ := w.(http.Flusher)
			_, _ = io.WriteString(w, "data: {\"id\":\"chatcmpl_stall_1\",\"choices\":[{\"delta\":{\"content\":\"Hi\"}}]}\n\n")
			if fl != nil {
				fl.Flush()
			}
			<-r.Context().Done()
		})

		fx := newTestFixture(t, fixtureOpts{
			upstreamHandler: stalledUpstream,
			initialBalance:  initialBalance,
			drainTimeout:    60 * time.Millisecond,
		})

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer close(settlementDone)
			fx.router.ServeHTTP(w, withPrincipal(r, ownerPrincipal()))
		}))
		defer ts.Close()

		reqCtx, cancelClient := context.WithCancel(context.Background())
		req, _ := http.NewRequestWithContext(reqCtx, http.MethodPost, ts.URL+"/api/v1/inference/chat/completions", strings.NewReader(`{"model":"hugo/fast","stream":true,"messages":[{"role":"user","content":"hang"}]}`))
		req.Header.Set("Content-Type", "application/json")

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("do request: %v", err)
		}
		scanner := bufio.NewScanner(resp.Body)
		scanner.Scan()
		cancelClient()
		_ = resp.Body.Close()

		select {
		case <-settlementDone:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for drain timeout cancellation and release")
		}

		acctCtx := ports.WithAccount(context.Background(), testAcctAcme)
		bal, err := fx.billStore.CreditBalances().Get(acctCtx, testAcctAcme)
		if err != nil {
			t.Fatalf("get balance: %v", err)
		}
		if bal.BalanceMicros != initialBalance {
			t.Fatalf("balance_micros = %d, want %d (0 billed on 0 usage)", bal.BalanceMicros, initialBalance)
		}
		if bal.ReservedMicros != 0 {
			t.Fatalf("reserved_micros = %d, want 0", bal.ReservedMicros)
		}
	})

	t.Run("upstream_500_maps_to_502_and_releases_reservation", func(t *testing.T) {
		const initialBalance int64 = 5_000_000
		errUpstream := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"error":"upstream boom"}`)
		})

		fx := newTestFixture(t, fixtureOpts{
			upstreamHandler: errUpstream,
			initialBalance:  initialBalance,
		})

		req := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", strings.NewReader(`{"model":"hugo/fast","messages":[{"role":"user","content":"hi"}]}`)), ownerPrincipal())
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		fx.router.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadGateway {
			t.Fatalf("status = %d, want 502; body=%s", rec.Code, rec.Body.String())
		}
		acctCtx := ports.WithAccount(context.Background(), testAcctAcme)
		bal, err := fx.billStore.CreditBalances().Get(acctCtx, testAcctAcme)
		if err != nil {
			t.Fatalf("get balance: %v", err)
		}
		if bal.BalanceMicros != initialBalance || bal.ReservedMicros != 0 {
			t.Fatalf("balance = (%d, reserved=%d), want (%d, 0)", bal.BalanceMicros, bal.ReservedMicros, initialBalance)
		}
	})
}

// TestAC4_RateLimitPerAccountAndPerKey verifies per-API-key and per-account
// token-bucket rate limiting with Retry-After and X-RateLimit-Remaining headers.
func TestAC4_RateLimitPerAccountAndPerKey(t *testing.T) {
	fx := newTestFixture(t, fixtureOpts{
		initialBalance: 10_000_000,
		limits: inferproxy.LimitsConfig{
			AccountRequests: 3,
			AccountWindow:   time.Minute,
			AccountBurst:    3,
			KeyRequests:     2,
			KeyWindow:       time.Minute,
			KeyBurst:        2,
		},
	})

	keyA := enforcer.Principal{
		Subject:    "key:01JKEYA0000000000000000001",
		AccountID:  testAcctAcme,
		AuthMethod: "api_key",
	}
	keyB := enforcer.Principal{
		Subject:    "key:01JKEYB0000000000000000002",
		AccountID:  testAcctAcme,
		AuthMethod: "api_key",
	}

	callModels := func(p enforcer.Principal) *httptest.ResponseRecorder {
		req := withPrincipal(httptest.NewRequest(http.MethodGet, "/api/v1/inference/models", nil), p)
		rec := httptest.NewRecorder()
		fx.router.ServeHTTP(rec, req)
		return rec
	}

	if rec := callModels(keyA); rec.Code != http.StatusOK || rec.Header().Get("X-RateLimit-Remaining") != "1" {
		t.Fatalf("keyA #1: status=%d remaining=%q", rec.Code, rec.Header().Get("X-RateLimit-Remaining"))
	}
	if rec := callModels(keyA); rec.Code != http.StatusOK || rec.Header().Get("X-RateLimit-Remaining") != "0" {
		t.Fatalf("keyA #2: status=%d remaining=%q", rec.Code, rec.Header().Get("X-RateLimit-Remaining"))
	}
	if rec := callModels(keyA); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("keyA #3: status=%d, want 429", rec.Code)
	} else {
		if rec.Header().Get("Retry-After") == "" {
			t.Fatalf("keyA #3 missing Retry-After header")
		}
		var prob httpx.Problem
		_ = json.Unmarshal(rec.Body.Bytes(), &prob)
		if prob.Code != httpx.CodeRateLimited {
			t.Fatalf("problem.code = %q, want %q", prob.Code, httpx.CodeRateLimited)
		}
	}

	if rec := callModels(keyB); rec.Code != http.StatusOK || rec.Header().Get("X-RateLimit-Remaining") != "0" {
		t.Fatalf("keyB #1: status=%d remaining=%q, want 200 and 0", rec.Code, rec.Header().Get("X-RateLimit-Remaining"))
	}
	if rec := callModels(keyB); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("keyB #2: status=%d, want 429 (account limit)", rec.Code)
	}

	fx.clock.Advance(time.Minute)
	if rec := callModels(keyA); rec.Code != http.StatusOK {
		t.Fatalf("keyA after window refill: status=%d, want 200", rec.Code)
	}
}

// TestAC5_ModelCatalogListPaginationAndMetadata verifies GET /api/v1/inference/models
// cursor pagination, disabled-model exclusion, CR-008 xAI metadata, CR-010
// aliases/cost_tier/reasoning flags, and 404 on disabled/unknown models.
func TestAC5_ModelCatalogListPaginationAndMetadata(t *testing.T) {
	fx := newTestFixture(t, fixtureOpts{initialBalance: 10_000_000})

	req1 := withPrincipal(httptest.NewRequest(http.MethodGet, "/api/v1/inference/models?limit=2", nil), ownerPrincipal())
	rec1 := httptest.NewRecorder()
	fx.router.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("page1 status = %d, want 200; body=%s", rec1.Code, rec1.Body.String())
	}
	if link := rec1.Header().Get(httpx.HeaderLink); !strings.Contains(link, `rel="next"`) {
		t.Fatalf("page1 missing RFC 8288 next Link header: %q", link)
	}

	var page1 struct {
		Items      []gen.InferenceModel `json:"items"`
		NextCursor string               `json:"next_cursor"`
	}
	if err := json.Unmarshal(rec1.Body.Bytes(), &page1); err != nil {
		t.Fatalf("decode page1: %v", err)
	}
	if len(page1.Items) != 2 || page1.NextCursor == "" {
		t.Fatalf("page1 items=%d next_cursor=%q, want 2 items and non-empty cursor", len(page1.Items), page1.NextCursor)
	}

	all := append([]gen.InferenceModel{}, page1.Items...)
	cursor := page1.NextCursor
	for cursor != "" {
		req := withPrincipal(httptest.NewRequest(http.MethodGet, "/api/v1/inference/models?limit=2&cursor="+cursor, nil), ownerPrincipal())
		rec := httptest.NewRecorder()
		fx.router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("paged status = %d; body=%s", rec.Code, rec.Body.String())
		}
		var page struct {
			Items      []gen.InferenceModel `json:"items"`
			NextCursor string               `json:"next_cursor"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
			t.Fatalf("decode page: %v", err)
		}
		all = append(all, page.Items...)
		cursor = page.NextCursor
	}

	if len(all) != 5 {
		t.Fatalf("total catalog items = %d, want 5", len(all))
	}
	byID := make(map[string]gen.InferenceModel, len(all))
	for _, m := range all {
		byID[m.Id] = m
	}
	if _, found := byID["openai/disabled-model"]; found {
		t.Fatal("disabled model appeared in catalog")
	}

	grok4, ok := byID["xai/grok-4"]
	if !ok {
		t.Fatal("missing xai/grok-4 in catalog")
	}
	if grok4.Provider != gen.InferenceModelProviderXai || grok4.ContextWindow == nil || *grok4.ContextWindow != 256000 {
		t.Fatalf("xai/grok-4 metadata mismatch: %+v", grok4)
	}
	if grok4.ReasoningEffort == nil || *grok4.ReasoningEffort {
		t.Fatalf("xai/grok-4 reasoning_effort should be false")
	}
	grokMini, ok := byID["xai/grok-3-mini"]
	if !ok {
		t.Fatal("missing xai/grok-3-mini in catalog")
	}
	if grokMini.ReasoningEffort == nil || !*grokMini.ReasoningEffort || grokMini.SupportsReasoningEffort == nil || !*grokMini.SupportsReasoningEffort {
		t.Fatalf("xai/grok-3-mini reasoning_effort should be true")
	}

	fast := byID["hugo/fast"]
	if fast.Provider != gen.InferenceModelProviderHugo || fast.InputPerMtokMicros == nil || *fast.InputPerMtokMicros != 1_000_000 {
		t.Fatalf("hugo/fast metadata mismatch: %+v", fast)
	}
	if fast.CostTier == nil || *fast.CostTier != gen.InferenceModelCostTierEconomy {
		t.Fatalf("hugo/fast cost_tier = %v, want economy", fast.CostTier)
	}

	reqDis := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", strings.NewReader(`{"model":"openai/disabled-model","messages":[{"role":"user","content":"hi"}]}`)), ownerPrincipal())
	reqDis.Header.Set("Content-Type", "application/json")
	recDis := httptest.NewRecorder()
	fx.router.ServeHTTP(recDis, reqDis)
	if recDis.Code != http.StatusNotFound {
		t.Fatalf("disabled model status = %d, want 404; body=%s", recDis.Code, recDis.Body.String())
	}
	if fx.bifrostHits.Load() != 0 {
		t.Fatalf("bifrost called for disabled model")
	}
}

// TestAC6_AuthzCasbinAllowDenyAndCrossTenant404 verifies AC6 & AUTH-TENANCY:
// fail-closed Casbin inference:use allow (owner/admin/member/api_key) and deny
// (viewer/approver/operator -> 403), unauthenticated -> 401, and cross-tenant
// account selector -> 404 with refusal audit row.
func TestAC6_AuthzCasbinAllowDenyAndCrossTenant404(t *testing.T) {
	fx := newTestFixture(t, fixtureOpts{
		initialBalance: 10_000_000,
		useCasbin:      true,
	})

	recUnauth := httptest.NewRecorder()
	fx.router.ServeHTTP(recUnauth, httptest.NewRequest(http.MethodGet, "/api/v1/inference/models", nil))
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", recUnauth.Code)
	}

	allowedSubjects := []enforcer.Principal{
		{Subject: "user:owner", AccountID: testAcctAcme, AccountSlug: "acme", AuthMethod: "session"},
		{Subject: "user:admin", AccountID: testAcctAcme, AccountSlug: "acme", AuthMethod: "session"},
		{Subject: "user:member", AccountID: testAcctAcme, AccountSlug: "acme", AuthMethod: "session"},
		{Subject: "key:acme-member", AccountID: testAcctAcme, AccountSlug: "acme", AuthMethod: "api_key"},
	}
	for _, p := range allowedSubjects {
		req := withPrincipal(httptest.NewRequest(http.MethodGet, "/api/v1/inference/models", nil), p)
		rec := httptest.NewRecorder()
		fx.router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("allowed principal %s got status %d, want 200; body=%s", p.Subject, rec.Code, rec.Body.String())
		}
	}

	for _, sub := range []string{"user:viewer", "user:approver", "user:operator"} {
		p := enforcer.Principal{Subject: sub, AccountID: testAcctAcme, AccountSlug: "acme", AuthMethod: "session"}
		req := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", strings.NewReader(`{"model":"hugo/fast","messages":[{"role":"user","content":"hello ac1"}]}`)), p)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		fx.router.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("denied principal %s got status %d, want 403; body=%s", sub, rec.Code, rec.Body.String())
		}
	}
	if fx.bifrostHits.Load() != 0 {
		t.Fatalf("bifrost called %d times on forbidden requests, want 0", fx.bifrostHits.Load())
	}

	reqHdr := withPrincipal(httptest.NewRequest(http.MethodGet, "/api/v1/inference/models", nil), ownerPrincipal())
	reqHdr.Header.Set(enforcer.HeaderTargetAccount, testAcctOther)
	recHdr := httptest.NewRecorder()
	fx.router.ServeHTTP(recHdr, reqHdr)
	if recHdr.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant header status = %d, want 404", recHdr.Code)
	}

	reqQ := withPrincipal(httptest.NewRequest(http.MethodGet, "/api/v1/inference/models?account_id="+testAcctOther, nil), ownerPrincipal())
	recQ := httptest.NewRecorder()
	fx.router.ServeHTTP(recQ, reqQ)
	if recQ.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant query status = %d, want 404", recQ.Code)
	}

	reqBody := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", strings.NewReader(`{"account_id":"`+testAcctOther+`","model":"hugo/fast","messages":[{"role":"user","content":"hi"}]}`)), ownerPrincipal())
	reqBody.Header.Set("Content-Type", "application/json")
	recBody := httptest.NewRecorder()
	fx.router.ServeHTTP(recBody, reqBody)
	if recBody.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant body status = %d, want 404", recBody.Code)
	}
	if got := len(fx.refusals.Events()); got != 3 {
		t.Fatalf("cross-tenant refusal audit count = %d, want 3", got)
	}
	if fx.bifrostHits.Load() != 0 {
		t.Fatalf("bifrost called on cross-tenant attempts")
	}
}

// TestAC7_OTelMetricsAndStructuredLogsNoIDsOrSecrets verifies AC7 & OBSERVABILITY.md:
// hugo.inference.tokens and hugo.inference.cost_micros emit with resource
// service.version and zero entity IDs in metric attributes; structured logs
// carry required fields and never leak prompts, API keys, virtual keys, or emails.
func TestAC7_OTelMetricsAndStructuredLogsNoIDsOrSecrets(t *testing.T) {
	const (
		promptCanary = "TOP_SECRET_USER_PROMPT_CANARY_998877"
		emailCanary  = "owner@acme.test"
	)

	canaryUpstream := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":     "chatcmpl_otel_1",
			"object": "chat.completion",
			"model":  "openai/fake-fast",
			"choices": []map[string]any{
				{"index": 0, "message": map[string]any{"role": "assistant", "content": "SECRET_ASSISTANT_REPLY_CANARY"}, "finish_reason": "stop"},
			},
			"usage": map[string]any{
				"prompt_tokens":     12,
				"completion_tokens": 7,
				"total_tokens":      19,
			},
		})
	})

	fx := newTestFixture(t, fixtureOpts{
		upstreamHandler: canaryUpstream,
		initialBalance:  10_000_000,
	})

	body := map[string]any{
		"model": "hugo/fast",
		"messages": []map[string]any{
			{"role": "user", "content": promptCanary + " " + emailCanary},
		},
	}
	raw, _ := json.Marshal(body)
	req := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", bytes.NewReader(raw)), ownerPrincipal())
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(ports.HeaderUsageRun, testRunID)
	req.Header.Set(ports.HeaderUsageBot, testBotAtlas)

	rec := httptest.NewRecorder()
	fx.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}

	var rm metricdata.ResourceMetrics
	if err := fx.metricRead.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}

	foundServiceVersion := false
	for _, kv := range rm.Resource.Attributes() {
		if kv.Key == semconv.ServiceVersionKey && kv.Value.AsString() == buildinfo.FullVersion() {
			foundServiceVersion = true
		}
	}
	if !foundServiceVersion {
		t.Fatalf("OTel resource missing service.version=%q", buildinfo.FullVersion())
	}

	forbiddenAttrKeys := map[string]bool{
		"account_id": true, "bot_id": true, "user_id": true,
		"run_id": true, "conversation_id": true, "selection_id": true, "upstream_id": true,
	}

	var gotInTokens, gotOutTokens, gotCostMicros int64
	for _, sm := range rm.ScopeMetrics {
		for _, metric := range sm.Metrics {
			switch metric.Name {
			case telemetry.MetricInferenceTokens:
				sum := metric.Data.(metricdata.Sum[int64])
				for _, dp := range sum.DataPoints {
					var dir, model string
					for _, kv := range dp.Attributes.ToSlice() {
						if forbiddenAttrKeys[string(kv.Key)] {
							t.Fatalf("forbidden ID attribute %q on %s", kv.Key, metric.Name)
						}
						if kv.Key == "direction" {
							dir = kv.Value.AsString()
						}
						if kv.Key == "model" {
							model = kv.Value.AsString()
						}
					}
					if model == "hugo/fast" && dir == "in" {
						gotInTokens += dp.Value
					}
					if model == "hugo/fast" && dir == "out" {
						gotOutTokens += dp.Value
					}
				}
			case telemetry.MetricInferenceCostMicros:
				sum := metric.Data.(metricdata.Sum[int64])
				for _, dp := range sum.DataPoints {
					for _, kv := range dp.Attributes.ToSlice() {
						if forbiddenAttrKeys[string(kv.Key)] {
							t.Fatalf("forbidden ID attribute %q on %s", kv.Key, metric.Name)
						}
					}
					gotCostMicros += dp.Value
				}
			}
		}
	}
	if gotInTokens != 12 || gotOutTokens != 7 {
		t.Fatalf("OTel hugo.inference.tokens = (in=%d, out=%d), want (12, 7)", gotInTokens, gotOutTokens)
	}
	if gotCostMicros != 26 {
		t.Fatalf("OTel hugo.inference.cost_micros = %d, want 26", gotCostMicros)
	}

	logs := fx.logBuf.String()
	if !strings.Contains(logs, `"msg":"infer.infer_proxy"`) {
		t.Fatalf("missing infer.infer_proxy structured log event; logs=%s", logs)
	}
	for _, secret := range []string{promptCanary, "SECRET_ASSISTANT_REPLY_CANARY", "vk-secret-canary-445566", emailCanary} {
		if strings.Contains(logs, secret) {
			t.Fatalf("structured logs leaked forbidden value %q", secret)
		}
	}
}

// TestAC8_ResponsesAndEmbeddingsEndpoints verifies POST /api/v1/inference/responses
// (both JSON and SSE) and POST /api/v1/inference/embeddings usage capture and
// settlement.
func TestAC8_ResponsesAndEmbeddingsEndpoints(t *testing.T) {
	multiUpstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/responses":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if stream, _ := body["stream"].(bool); stream {
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"OK\"}\n\n")
				_, _ = io.WriteString(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_sse_1\",\"model\":\"openai/fake-fast\",\"usage\":{\"input_tokens\":10,\"output_tokens\":5,\"total_tokens\":15}}}\n\n")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":          "resp_json_1",
				"object":      "response",
				"model":       "openai/fake-fast",
				"output_text": "All good",
				"usage": map[string]any{
					"input_tokens":  20,
					"output_tokens": 10,
					"total_tokens":  30,
				},
			})
		case "/v1/embeddings":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":     "emb_1",
				"object": "list",
				"model":  "openai/text-embedding-3-small",
				"data": []map[string]any{
					{"object": "embedding", "index": 0, "embedding": []float64{0.1, -0.2}},
				},
				"usage": map[string]any{
					"prompt_tokens": 100,
					"total_tokens":  100,
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	const initialBalance int64 = 10_000_000
	fx := newTestFixture(t, fixtureOpts{
		upstreamHandler: multiUpstream,
		initialBalance:  initialBalance,
	})

	reqRespSSE := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/responses", strings.NewReader(`{"model":"hugo/fast","stream":true,"input":"status?"}`)), ownerPrincipal())
	reqRespSSE.Header.Set("Content-Type", "application/json")
	recRespSSE := httptest.NewRecorder()
	fx.router.ServeHTTP(recRespSSE, reqRespSSE)
	if recRespSSE.Code != http.StatusOK || !strings.Contains(recRespSSE.Body.String(), "response.completed") {
		t.Fatalf("responses SSE failed: status=%d body=%s", recRespSSE.Code, recRespSSE.Body.String())
	}

	reqRespJSON := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/responses", strings.NewReader(`{"model":"hugo/fast","input":"status?"}`)), ownerPrincipal())
	reqRespJSON.Header.Set("Content-Type", "application/json")
	recRespJSON := httptest.NewRecorder()
	fx.router.ServeHTTP(recRespJSON, reqRespJSON)
	if recRespJSON.Code != http.StatusOK {
		t.Fatalf("responses JSON failed: status=%d body=%s", recRespJSON.Code, recRespJSON.Body.String())
	}

	reqEmb := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/embeddings", strings.NewReader(`{"model":"hugo/embed","input":"embed me"}`)), ownerPrincipal())
	reqEmb.Header.Set("Content-Type", "application/json")
	recEmb := httptest.NewRecorder()
	fx.router.ServeHTTP(recEmb, reqEmb)
	if recEmb.Code != http.StatusOK {
		t.Fatalf("embeddings failed: status=%d body=%s", recEmb.Code, recEmb.Body.String())
	}

	reqEmbStream := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/embeddings", strings.NewReader(`{"model":"hugo/embed","stream":true,"input":"embed me"}`)), ownerPrincipal())
	reqEmbStream.Header.Set("Content-Type", "application/json")
	recEmbStream := httptest.NewRecorder()
	fx.router.ServeHTTP(recEmbStream, reqEmbStream)
	if recEmbStream.Code != http.StatusUnprocessableEntity {
		t.Fatalf("embeddings stream=true status = %d, want 422", recEmbStream.Code)
	}

	acctCtx := ports.WithAccount(context.Background(), testAcctAcme)
	bal, err := fx.billStore.CreditBalances().Get(acctCtx, testAcctAcme)
	if err != nil {
		t.Fatalf("get balance: %v", err)
	}
	const wantTotalDebited int64 = 20 + 40 + 50
	if bal.BalanceMicros != initialBalance-wantTotalDebited || bal.ReservedMicros != 0 {
		t.Fatalf("balance = (%d, reserved=%d), want (%d, 0)", bal.BalanceMicros, bal.ReservedMicros, initialBalance-wantTotalDebited)
	}
}

// TestAC9_BYOKSeparationAndF22StagedSelectionAndWireApp verifies:
// (a) strict separation between platform_managed Bifrost inference and tenant_byok/local;
// (b) F22 {selection_id} staged prompt consumption, replay 410, expiry 410, and local target 422;
// (c) WireApp composition on hugo-cloud RoleAPI.
func TestAC9_BYOKSeparationAndF22StagedSelectionAndWireApp(t *testing.T) {
	t.Run("rejects_tenant_byok_and_local_models_without_calling_bifrost", func(t *testing.T) {
		const initialBalance int64 = 5_000_000
		fx := newTestFixture(t, fixtureOpts{initialBalance: initialBalance})

		cases := []struct {
			name    string
			headers map[string]string
			body    string
		}{
			{
				name:    "header_openai_api_key",
				headers: map[string]string{"X-Openai-Api-Key": "sk-byok-secret-1111"},
				body:    `{"model":"hugo/fast","messages":[{"role":"user","content":"hi"}]}`,
			},
			{
				name:    "header_spoofed_bifrost_vk",
				headers: map[string]string{"X-Bf-Vk": "vk-spoofed-2222"},
				body:    `{"model":"hugo/fast","messages":[{"role":"user","content":"hi"}]}`,
			},
			{
				name:    "header_credential_source_tenant_byok",
				headers: map[string]string{"X-Hugo-Credential-Source": "tenant_byok"},
				body:    `{"model":"hugo/fast","messages":[{"role":"user","content":"hi"}]}`,
			},
			{
				name:    "header_hosted_by_byok",
				headers: map[string]string{"X-Hugo-Hosted-By": "byok"},
				body:    `{"model":"hugo/fast","messages":[{"role":"user","content":"hi"}]}`,
			},
			{
				name: "body_api_key",
				body: `{"model":"hugo/fast","api_key":"sk-byok-secret-3333","messages":[{"role":"user","content":"hi"}]}`,
			},
			{
				name: "body_credential_source_tenant_byok",
				body: `{"model":"hugo/fast","credential_source":"tenant_byok","messages":[{"role":"user","content":"hi"}]}`,
			},
			{
				name: "body_local_model_ref",
				body: `{"model":"local:ollama/llama3","messages":[{"role":"user","content":"hi"}]}`,
			},
		}

		for _, tc := range cases {
			req := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", strings.NewReader(tc.body)), ownerPrincipal())
			req.Header.Set("Content-Type", "application/json")
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			fx.router.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("case %s: status = %d, want 422; body=%s", tc.name, rec.Code, rec.Body.String())
			}
		}

		if fx.bifrostHits.Load() != 0 {
			t.Fatalf("bifrost called %d times on BYOK/local rejections, want 0", fx.bifrostHits.Load())
		}
		acctCtx := ports.WithAccount(context.Background(), testAcctAcme)
		bal, _ := fx.billStore.CreditBalances().Get(acctCtx, testAcctAcme)
		if bal.BalanceMicros != initialBalance || bal.ReservedMicros != 0 {
			t.Fatalf("credit balance touched by rejected BYOK calls: %+v", bal)
		}
		logs := fx.logBuf.String()
		for _, leaked := range []string{"sk-byok-secret-1111", "vk-spoofed-2222", "sk-byok-secret-3333"} {
			if strings.Contains(logs, leaked) {
				t.Fatalf("logs leaked rejected BYOK credential %q", leaked)
			}
		}
	})

	t.Run("f22_staged_selection_consume_replay_expiry_and_local_reject", func(t *testing.T) {
		fx := newTestFixture(t, fixtureOpts{initialBalance: 10_000_000})
		acctCtx := ports.WithAccount(context.Background(), testAcctAcme)

		selCloud := "01J000000000000000000SE1C1"
		_, err := fx.stageStore.Put(acctCtx, modelselect.StagedPrompt{
			SelectionID:     selCloud,
			AccountID:       testAcctAcme,
			BotID:           testBotAtlas,
			ConversationID:  testConvID,
			ActorUserID:     testUserOwner,
			ModeRequested:   modelselect.SelectionModeCloud,
			ResolvedTarget:  "cloud:hugo/fast",
			ReasoningEffort: modelselect.ReasoningEffortAuto,
			PromptPayload:   []byte(`{"messages":[{"role":"user","content":"hello ac1"}]}`),
		}, 60*time.Second)
		if err != nil {
			t.Fatalf("stage put cloud: %v", err)
		}

		req1 := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", strings.NewReader(`{"selection_id":"`+selCloud+`","conversation_id":"`+testConvID+`"}`)), ownerPrincipal())
		req1.Header.Set("Content-Type", "application/json")
		req1.Header.Set(ports.HeaderUsageRun, testRunID)
		rec1 := httptest.NewRecorder()
		fx.router.ServeHTTP(rec1, req1)
		if rec1.Code != http.StatusOK {
			t.Fatalf("staged consume #1 status = %d, want 200; body=%s", rec1.Code, rec1.Body.String())
		}
		receipt, err := fx.meter.RunReceipt(acctCtx, testRunID)
		if err != nil || receipt.TotalEvents != 1 || receipt.Items[0].SelectionID != selCloud {
			t.Fatalf("staged selection attribution mismatch: err=%v receipt=%+v", err, receipt)
		}

		req2 := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", strings.NewReader(`{"selection_id":"`+selCloud+`","conversation_id":"`+testConvID+`"}`)), ownerPrincipal())
		req2.Header.Set("Content-Type", "application/json")
		rec2 := httptest.NewRecorder()
		fx.router.ServeHTTP(rec2, req2)
		if rec2.Code != http.StatusGone {
			t.Fatalf("staged replay status = %d, want 410; body=%s", rec2.Code, rec2.Body.String())
		}
		var prob2 httpx.Problem
		_ = json.Unmarshal(rec2.Body.Bytes(), &prob2)
		if prob2.Code != "stage_already_consumed" {
			t.Fatalf("replay problem.code = %q, want stage_already_consumed", prob2.Code)
		}

		selLocal := "01J000000000000000000SE1C2"
		_, err = fx.stageStore.Put(acctCtx, modelselect.StagedPrompt{
			SelectionID:    selLocal,
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			ConversationID: testConvID,
			ActorUserID:    testUserOwner,
			ModeRequested:  modelselect.SelectionModeManual,
			ResolvedTarget: "local:ollama/llama3",
			PromptPayload:  []byte(`{"messages":[{"role":"user","content":"local only"}]}`),
		}, 60*time.Second)
		if err != nil {
			t.Fatalf("stage put local: %v", err)
		}
		hitsBeforeLocal := fx.bifrostHits.Load()
		reqLocal := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", strings.NewReader(`{"selection_id":"`+selLocal+`","conversation_id":"`+testConvID+`"}`)), ownerPrincipal())
		reqLocal.Header.Set("Content-Type", "application/json")
		recLocal := httptest.NewRecorder()
		fx.router.ServeHTTP(recLocal, reqLocal)
		if recLocal.Code != http.StatusUnprocessableEntity {
			t.Fatalf("staged local target status = %d, want 422; body=%s", recLocal.Code, recLocal.Body.String())
		}
		if fx.bifrostHits.Load() != hitsBeforeLocal {
			t.Fatalf("bifrost called for staged local target")
		}

		selExp := "01J000000000000000000SE1C3"
		_, err = fx.stageStore.Put(acctCtx, modelselect.StagedPrompt{
			SelectionID:    selExp,
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			ConversationID: testConvID,
			ActorUserID:    testUserOwner,
			ModeRequested:  modelselect.SelectionModeCloud,
			ResolvedTarget: "cloud:hugo/fast",
			PromptPayload:  []byte(`{"messages":[{"role":"user","content":"late"}]}`),
		}, 30*time.Second)
		if err != nil {
			t.Fatalf("stage put exp: %v", err)
		}
		fx.clock.Advance(45 * time.Second)
		reqExp := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", strings.NewReader(`{"selection_id":"`+selExp+`","conversation_id":"`+testConvID+`"}`)), ownerPrincipal())
		reqExp.Header.Set("Content-Type", "application/json")
		recExp := httptest.NewRecorder()
		fx.router.ServeHTTP(recExp, reqExp)
		if recExp.Code != http.StatusGone {
			t.Fatalf("expired stage status = %d, want 410; body=%s", recExp.Code, recExp.Body.String())
		}
		var probExp httpx.Problem
		_ = json.Unmarshal(recExp.Body.Bytes(), &probExp)
		if probExp.Code != "stage_expired" {
			t.Fatalf("expired problem.code = %q, want stage_expired", probExp.Code)
		}
	})

	t.Run("wire_app_mounts_inference_routes_on_role_api", func(t *testing.T) {
		ctx := context.Background()
		dbPath := filepath.Join(t.TempDir(), "wire_test.db")
		coreSt, err := corestore.Open(ctx, corestore.Config{
			Dialect: corestore.DialectSQLite,
			DSN:     dbPath,
		})
		if err != nil {
			t.Fatalf("open corestore sqlite: %v", err)
		}
		t.Cleanup(func() { _ = coreSt.Close() })
		if err := coreSt.Migrate(ctx); err != nil {
			t.Fatalf("migrate corestore: %v", err)
		}
		if err := inferproxy.ApplyCatalogSQLiteSchema(ctx, coreSt.DB()); err != nil {
			t.Fatalf("apply schema: %v", err)
		}
		seedPriceRows(t, coreSt.DB())

		kek := make([]byte, 32)
		_, _ = io.ReadFull(rand.Reader, kek)
		t.Setenv("KMS_KEY_DATA", base64.StdEncoding.EncodeToString(kek))

		a := &app.App{
			Config: app.Config{
				Role:            app.RoleAPI,
				ServiceName:     "hugo-cloud-api",
				BifrostURL:      "http://127.0.0.1:18080",
				BifrostVKHeader: upstream.DefaultVKHeader,
			},
			Clock:  ports.RealClock{},
			Logger: slog.New(slog.DiscardHandler),
			Repos:  app.NewRepos(),
		}
		a.Repos.Register("core.store", coreSt)

		inferproxy.WireApp(a)
		if a.Server == nil {
			t.Fatal("WireApp did not register a.Server")
		}

		r := chi.NewRouter()
		gen.HandlerFromMux(a.Server, r)

		req := withPrincipal(httptest.NewRequest(http.MethodGet, "/api/v1/inference/models", nil), ownerPrincipal())
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("wired GET /api/v1/inference/models status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), `"hugo/fast"`) {
			t.Fatalf("wired models response missing hugo/fast: %s", rec.Body.String())
		}
	})
}

// TestBugbot1_IdempotencyKeyPreventsFreeInference verifies that:
// (a) malformed/overlong Idempotency-Key returns 400 before calling Bifrost;
// (b) repeated Idempotency-Key with identical non-streaming payload replays the
//
//	cached JSON response without calling Bifrost again or double-debiting;
//
// (c) repeated Idempotency-Key with a DIFFERENT payload returns 409 Conflict
//
//	without calling Bifrost (preventing free unlimited inference);
//
// (d) repeated Idempotency-Key on a streaming request (in-flight or completed)
//
//	returns 409 Conflict without calling Bifrost;
//
// (e) keys are isolated by (accountID, principalID, Idempotency-Key).
func TestBugbot1_IdempotencyKeyPreventsFreeInference(t *testing.T) {
	t.Run("invalid_key_rejected_400_without_bifrost", func(t *testing.T) {
		fx := newTestFixture(t, fixtureOpts{initialBalance: 10_000_000})
		for _, badKey := range []string{"   ", "bad key with spaces", strings.Repeat("k", 129)} {
			req := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", strings.NewReader(`{"model":"hugo/fast","stream":false,"messages":[{"role":"user","content":"hello ac1"}]}`)), ownerPrincipal())
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set(httpx.HeaderIdempotencyKey, badKey)
			rec := httptest.NewRecorder()
			fx.router.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("bad key %q status = %d, want 400; body=%s", badKey, rec.Code, rec.Body.String())
			}
		}
		if fx.bifrostHits.Load() != 0 {
			t.Fatalf("bifrost called %d times on invalid Idempotency-Key, want 0", fx.bifrostHits.Load())
		}
	})

	t.Run("non_stream_replay_and_payload_mismatch_conflict", func(t *testing.T) {
		const initialBalance int64 = 10_000_000
		fx := newTestFixture(t, fixtureOpts{initialBalance: initialBalance})
		acctCtx := ports.WithAccount(context.Background(), testAcctAcme)

		bodyA := `{"model":"hugo/fast","stream":false,"messages":[{"role":"user","content":"hello ac1"}]}`
		req1 := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", strings.NewReader(bodyA)), ownerPrincipal())
		req1.Header.Set("Content-Type", "application/json")
		req1.Header.Set(httpx.HeaderIdempotencyKey, "idem-chat-001")
		rec1 := httptest.NewRecorder()
		fx.router.ServeHTTP(rec1, req1)
		if rec1.Code != http.StatusOK {
			t.Fatalf("req1 status = %d, want 200; body=%s", rec1.Code, rec1.Body.String())
		}
		if fx.bifrostHits.Load() != 1 {
			t.Fatalf("bifrost hits after req1 = %d, want 1", fx.bifrostHits.Load())
		}
		balAfter1, _ := fx.billStore.CreditBalances().Get(acctCtx, testAcctAcme)
		if balAfter1.BalanceMicros >= initialBalance || balAfter1.ReservedMicros != 0 {
			t.Fatalf("unexpected balance after req1: %+v", balAfter1)
		}

		// Repeat with semantically identical JSON (different whitespace/key order):
		// must replay cached response with 0 extra Bifrost calls and 0 extra debit.
		bodyASame := `{"messages": [{"content": "hello ac1", "role": "user"}], "stream": false, "model": "hugo/fast"}`
		req2 := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", strings.NewReader(bodyASame)), ownerPrincipal())
		req2.Header.Set("Content-Type", "application/json")
		req2.Header.Set(httpx.HeaderIdempotencyKey, "idem-chat-001")
		rec2 := httptest.NewRecorder()
		fx.router.ServeHTTP(rec2, req2)
		if rec2.Code != http.StatusOK {
			t.Fatalf("req2 replay status = %d, want 200; body=%s", rec2.Code, rec2.Body.String())
		}
		if rec2.Body.String() != rec1.Body.String() {
			t.Fatalf("replayed body mismatch:\ngot:  %s\nwant: %s", rec2.Body.String(), rec1.Body.String())
		}
		if fx.bifrostHits.Load() != 1 {
			t.Fatalf("bifrost called on replay: hits = %d, want 1", fx.bifrostHits.Load())
		}
		balAfter2, _ := fx.billStore.CreditBalances().Get(acctCtx, testAcctAcme)
		if balAfter2.BalanceMicros != balAfter1.BalanceMicros || balAfter2.ReservedMicros != 0 {
			t.Fatalf("balance changed on idempotent replay: before=%+v after=%+v", balAfter1, balAfter2)
		}

		// Repeat SAME key with DIFFERENT prompt: MUST return 409 Conflict and NEVER call Bifrost!
		bodyB := `{"model":"hugo/fast","stream":false,"messages":[{"role":"user","content":"free inference exploit"}]}`
		req3 := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", strings.NewReader(bodyB)), ownerPrincipal())
		req3.Header.Set("Content-Type", "application/json")
		req3.Header.Set(httpx.HeaderIdempotencyKey, "idem-chat-001")
		rec3 := httptest.NewRecorder()
		fx.router.ServeHTTP(rec3, req3)
		if rec3.Code != http.StatusConflict {
			t.Fatalf("req3 conflict status = %d, want 409; body=%s", rec3.Code, rec3.Body.String())
		}
		var prob httpx.Problem
		_ = json.Unmarshal(rec3.Body.Bytes(), &prob)
		if prob.Code != httpx.CodeIdempotencyKeyReuse {
			t.Fatalf("req3 problem.code = %q, want %q", prob.Code, httpx.CodeIdempotencyKeyReuse)
		}
		if fx.bifrostHits.Load() != 1 {
			t.Fatalf("bifrost called on conflicting Idempotency-Key! hits = %d, want 1", fx.bifrostHits.Load())
		}

		// Different principal in same account with same Idempotency-Key is isolated and succeeds.
		otherUser := enforcer.Principal{
			Subject:     "user:01J000000000000000000WNER2",
			UserID:      "01J000000000000000000WNER2",
			AccountID:   testAcctAcme,
			AccountSlug: "acme",
			AuthMethod:  "jwt",
		}
		reqOtherPrincipal := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", strings.NewReader(bodyB)), otherUser)
		reqOtherPrincipal.Header.Set("Content-Type", "application/json")
		reqOtherPrincipal.Header.Set(httpx.HeaderIdempotencyKey, "idem-chat-001")
		recOther := httptest.NewRecorder()
		fx.router.ServeHTTP(recOther, reqOtherPrincipal)
		if recOther.Code != http.StatusOK {
			t.Fatalf("different principal same key status = %d, want 200; body=%s", recOther.Code, recOther.Body.String())
		}
		if fx.bifrostHits.Load() != 2 {
			t.Fatalf("bifrost hits after isolated principal = %d, want 2", fx.bifrostHits.Load())
		}
	})

	t.Run("streaming_inflight_and_completed_reuse_rejected_409", func(t *testing.T) {
		streamStarted := make(chan struct{})
		releaseStream := make(chan struct{})
		var upHits atomic.Int64

		upstreamH := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			upHits.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("X-Request-Id", "up_stream_idem_1")
			w.WriteHeader(http.StatusOK)
			fl, _ := w.(http.Flusher)
			_, _ = w.Write([]byte("data: {\"id\":\"up_stream_idem_1\",\"model\":\"openai/fake-fast\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"}}]}\n\n"))
			if fl != nil {
				fl.Flush()
			}
			select {
			case <-streamStarted:
			default:
				close(streamStarted)
			}
			<-releaseStream
			_, _ = w.Write([]byte("data: {\"id\":\"up_stream_idem_1\",\"model\":\"openai/fake-fast\",\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5,\"total_tokens\":15}}\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
			if fl != nil {
				fl.Flush()
			}
		})

		fx := newTestFixture(t, fixtureOpts{initialBalance: 10_000_000, upstreamHandler: upstreamH})
		streamBody := `{"model":"hugo/fast","stream":true,"messages":[{"role":"user","content":"stream once"}]}`

		done1 := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			req1 := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", strings.NewReader(streamBody)), ownerPrincipal())
			req1.Header.Set("Content-Type", "application/json")
			req1.Header.Set(httpx.HeaderIdempotencyKey, "idem-stream-001")
			rec1 := httptest.NewRecorder()
			fx.router.ServeHTTP(rec1, req1)
			done1 <- rec1
		}()

		<-streamStarted

		// Concurrent in-flight request with same key -> 409 Conflict immediately, 0 extra Bifrost calls.
		reqInflight := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", strings.NewReader(streamBody)), ownerPrincipal())
		reqInflight.Header.Set("Content-Type", "application/json")
		reqInflight.Header.Set(httpx.HeaderIdempotencyKey, "idem-stream-001")
		recInflight := httptest.NewRecorder()
		fx.router.ServeHTTP(recInflight, reqInflight)
		if recInflight.Code != http.StatusConflict {
			t.Fatalf("in-flight duplicate status = %d, want 409; body=%s", recInflight.Code, recInflight.Body.String())
		}

		close(releaseStream)
		rec1 := <-done1
		if rec1.Code != http.StatusOK {
			t.Fatalf("first stream status = %d, want 200", rec1.Code)
		}

		// Subsequent retry after streaming finished -> 409 Conflict, 0 extra Bifrost calls.
		reqAfter := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", strings.NewReader(streamBody)), ownerPrincipal())
		reqAfter.Header.Set("Content-Type", "application/json")
		reqAfter.Header.Set(httpx.HeaderIdempotencyKey, "idem-stream-001")
		recAfter := httptest.NewRecorder()
		fx.router.ServeHTTP(recAfter, reqAfter)
		if recAfter.Code != http.StatusConflict {
			t.Fatalf("post-stream duplicate status = %d, want 409; body=%s", recAfter.Code, recAfter.Body.String())
		}
		if upHits.Load() != 1 {
			t.Fatalf("upstream streaming hits = %d, want 1", upHits.Load())
		}
	})
}

// TestBugbot2_ForcesIncludeUsageTrueOnStreamingChatCompletion verifies that
// client-supplied stream_options.include_usage=false is overwritten to true
// before forwarding to Bifrost so callers cannot suppress billing usage chunks.
func TestBugbot2_ForcesIncludeUsageTrueOnStreamingChatCompletion(t *testing.T) {
	var (
		mu             sync.Mutex
		capturedBodies [][]byte
	)
	upstreamH := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		capturedBodies = append(capturedBodies, b)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Request-Id", "up_inc_usage_1")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: {\"id\":\"up_inc_usage_1\",\"model\":\"openai/fake-fast\",\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5,\"total_tokens\":15}}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	})

	fx := newTestFixture(t, fixtureOpts{initialBalance: 10_000_000, upstreamHandler: upstreamH})
	body := `{"model":"hugo/fast","stream":true,"stream_options":{"include_usage":false},"messages":[{"role":"user","content":"try to hide usage"}]}`
	req := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", strings.NewReader(body)), ownerPrincipal())
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	fx.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}

	mu.Lock()
	defer mu.Unlock()
	if len(capturedBodies) != 1 {
		t.Fatalf("capturedBodies len = %d, want 1", len(capturedBodies))
	}
	var forwarded map[string]any
	if err := json.Unmarshal(capturedBodies[0], &forwarded); err != nil {
		t.Fatalf("unmarshal forwarded payload: %v", err)
	}
	opts, ok := forwarded["stream_options"].(map[string]any)
	if !ok {
		t.Fatalf("forwarded stream_options missing or wrong type: %#v", forwarded["stream_options"])
	}
	inc, ok := opts["include_usage"].(bool)
	if !ok || !inc {
		t.Fatalf("forwarded stream_options.include_usage = %#v, want true", opts["include_usage"])
	}
}

// TestBugbot3_PreValidatesAttributionULIDsBeforeBifrost verifies that malformed
// or overlong (>26 char) attribution ULID headers and JSON body fields are
// rejected with 422 before reserving credit or forwarding to Bifrost.
func TestBugbot3_PreValidatesAttributionULIDsBeforeBifrost(t *testing.T) {
	const initialBalance int64 = 10_000_000
	fx := newTestFixture(t, fixtureOpts{initialBalance: initialBalance})
	overlong := strings.Repeat("0", 27)

	cases := []struct {
		name    string
		headers map[string]string
		body    string
	}{
		{
			name:    "header_run_overlong",
			headers: map[string]string{ports.HeaderUsageRun: overlong},
			body:    `{"model":"hugo/fast","messages":[{"role":"user","content":"hi"}]}`,
		},
		{
			name:    "header_root_run_invalid",
			headers: map[string]string{ports.HeaderUsageRootRun: "not-a-ulid"},
			body:    `{"model":"hugo/fast","messages":[{"role":"user","content":"hi"}]}`,
		},
		{
			name:    "header_bot_invalid",
			headers: map[string]string{ports.HeaderUsageBot: "bot_short"},
			body:    `{"model":"hugo/fast","messages":[{"role":"user","content":"hi"}]}`,
		},
		{
			name:    "header_conversation_overlong",
			headers: map[string]string{"X-Hugo-Conversation": overlong},
			body:    `{"model":"hugo/fast","messages":[{"role":"user","content":"hi"}]}`,
		},
		{
			name:    "header_selection_invalid",
			headers: map[string]string{ports.HeaderUsageSelection: "sel-123"},
			body:    `{"model":"hugo/fast","messages":[{"role":"user","content":"hi"}]}`,
		},
		{
			name:    "header_selection_id_invalid",
			headers: map[string]string{"X-Hugo-Selection-Id": "bad-sel-id"},
			body:    `{"model":"hugo/fast","messages":[{"role":"user","content":"hi"}]}`,
		},
		{
			name: "body_run_id_overlong",
			body: `{"model":"hugo/fast","run_id":"` + overlong + `","messages":[{"role":"user","content":"hi"}]}`,
		},
		{
			name: "body_root_run_id_invalid",
			body: `{"model":"hugo/fast","root_run_id":"invalid","messages":[{"role":"user","content":"hi"}]}`,
		},
		{
			name: "body_bot_id_non_string",
			body: `{"model":"hugo/fast","bot_id":12345,"messages":[{"role":"user","content":"hi"}]}`,
		},
		{
			name: "body_conversation_id_invalid",
			body: `{"model":"hugo/fast","conversation_id":"conv_123","messages":[{"role":"user","content":"hi"}]}`,
		},
		{
			name: "body_selection_id_overlong",
			body: `{"model":"hugo/fast","selection_id":"` + overlong + `","messages":[{"role":"user","content":"hi"}]}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", strings.NewReader(tc.body)), ownerPrincipal())
			req.Header.Set("Content-Type", "application/json")
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			fx.router.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("status = %d, want 422; body=%s", rec.Code, rec.Body.String())
			}
		})
	}

	if fx.bifrostHits.Load() != 0 {
		t.Fatalf("bifrost called %d times on invalid attribution ULIDs, want 0", fx.bifrostHits.Load())
	}
	acctCtx := ports.WithAccount(context.Background(), testAcctAcme)
	bal, _ := fx.billStore.CreditBalances().Get(acctCtx, testAcctAcme)
	if bal.BalanceMicros != initialBalance || bal.ReservedMicros != 0 {
		t.Fatalf("credit balance touched on invalid attribution ULIDs: %+v", bal)
	}
}

// TestBugbot4_AnthropicCachedTokensNotDoubleBilled verifies that OpenAI-compatible
// Bifrost responses for Anthropic models (inclusive prompt_tokens + cached_tokens,
// including both partial and 100% cache hits) settle exact uncached + cache_read
// token counts through meter.NormalizeTokens without double-billing cached input.
func TestBugbot4_AnthropicCachedTokensNotDoubleBilled(t *testing.T) {
	// Rates: $10/Mtok input (10_000_000 micros), $1/Mtok cache_read (1_000_000 micros), $20/Mtok output (20_000_000 micros).
	// Case 1 (partial cache hit): prompt_tokens=1000, cached_tokens=800, completion_tokens=100
	//   -> uncached=200 ($0.002 = 2000 micros), cache_read=800 ($0.0008 = 800 micros), output=100 ($0.002 = 2000 micros)
	//   -> total billed = 4800 micros (NOT 1000 uncached + 800 cache_read = 12800 micros!).
	// Case 2 (100% cache hit): prompt_tokens=1000, cached_tokens=1000, completion_tokens=50
	//   -> uncached=0, cache_read=1000 (1000 micros), output=50 (1000 micros)
	//   -> total billed = 2000 micros (NOT 1000 uncached + 1000 cache_read = 12000 micros!).
	var reqNum atomic.Int64
	upstreamH := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := reqNum.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch n {
		case 1:
			w.Header().Set("X-Request-Id", "up_anth_partial")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"up_anth_partial","model":"anthropic/claude-3-7-sonnet","choices":[{"index":0,"message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":1000,"completion_tokens":100,"total_tokens":1100,"prompt_tokens_details":{"cached_tokens":800}}}`))
		case 2:
			w.Header().Set("X-Request-Id", "up_anth_resp_partial")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"up_anth_resp_partial","model":"anthropic/claude-3-7-sonnet","output":[{"type":"message","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":1000,"output_tokens":100,"total_tokens":1100,"input_tokens_details":{"cached_tokens":800}}}`))
		default:
			w.Header().Set("X-Request-Id", "up_anth_full")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"up_anth_full","model":"anthropic/claude-3-7-sonnet","choices":[{"index":0,"message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":1000,"completion_tokens":50,"total_tokens":1050,"prompt_tokens_details":{"cached_tokens":1000}}}`))
		}
	})

	const initialBalance int64 = 10_000_000
	fx := newTestFixture(t, fixtureOpts{initialBalance: initialBalance, upstreamHandler: upstreamH})

	if err := fx.db.Exec(
		`INSERT INTO price_list (
			model, upstream_model, enabled,
			input_per_mtok_micros, output_per_mtok_micros,
			cache_read_per_mtok_micros, cache_write_per_mtok_micros,
			reasoning_per_mtok_micros, embedding_per_mtok_micros,
			unit_price_micros, unit_kind, markup_bps, sku_kind, provider,
			rate_card_version, aliases, cost_tier, supports_reasoning_effort, router_eligible
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"anthropic/claude-3-7-sonnet", "anthropic/claude-3-7-sonnet", true,
		int64(10_000_000), int64(20_000_000),
		int64(1_000_000), int64(0),
		int64(0), int64(0),
		int64(0), "token", 0, "llm", "anthropic",
		"v1", `[]`, "flagship", true, true,
	).Error; err != nil {
		t.Fatalf("insert anthropic price row: %v", err)
	}

	acctCtx := ports.WithAccount(context.Background(), testAcctAcme)

	// Call 1: partial cache hit (1000 prompt, 800 cached -> 200 uncached + 800 cache_read).
	run1 := "01J000000000000000000ANTH1"
	req1 := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", strings.NewReader(`{"model":"anthropic/claude-3-7-sonnet","stream":false,"messages":[{"role":"user","content":"cached prompt"}]}`)), ownerPrincipal())
	req1.Header.Set("Content-Type", "application/json")
	req1.Header.Set(ports.HeaderUsageRun, run1)
	rec1 := httptest.NewRecorder()
	fx.router.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("call 1 status = %d, want 200; body=%s", rec1.Code, rec1.Body.String())
	}
	rcpt1, err := fx.meter.RunReceipt(acctCtx, run1)
	if err != nil || len(rcpt1.Items) != 1 {
		t.Fatalf("run1 receipt err=%v items=%d", err, len(rcpt1.Items))
	}
	tok1 := rcpt1.Items[0].Tokens
	if tok1.UncachedInputTokens != 200 || tok1.CacheReadTokens != 800 || tok1.InputTokens != 1000 {
		t.Fatalf("partial cache hit tokens = %+v, want uncached=200 cache_read=800 input=1000", tok1)
	}
	if rcpt1.Items[0].BilledCostMicros != 4800 {
		t.Fatalf("partial cache hit billed = %d, want 4800 (not double-billed 12800)", rcpt1.Items[0].BilledCostMicros)
	}

	// Call 2: Responses API inclusive format (input_tokens=1000, cached_tokens=800 -> 200 uncached + 800 cache_read).
	run2 := "01J000000000000000000ANTH2"
	req2 := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/responses", strings.NewReader(`{"model":"anthropic/claude-3-7-sonnet","input":"cached prompt"}`)), ownerPrincipal())
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set(ports.HeaderUsageRun, run2)
	rec2 := httptest.NewRecorder()
	fx.router.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("call 2 status = %d, want 200; body=%s", rec2.Code, rec2.Body.String())
	}
	rcpt2, err := fx.meter.RunReceipt(acctCtx, run2)
	if err != nil || len(rcpt2.Items) != 1 {
		t.Fatalf("run2 receipt err=%v items=%d", err, len(rcpt2.Items))
	}
	tok2 := rcpt2.Items[0].Tokens
	if tok2.UncachedInputTokens != 200 || tok2.CacheReadTokens != 800 || tok2.InputTokens != 1000 {
		t.Fatalf("responses partial cache hit tokens = %+v, want uncached=200 cache_read=800 input=1000", tok2)
	}
	if rcpt2.Items[0].BilledCostMicros != 4800 {
		t.Fatalf("responses partial cache hit billed = %d, want 4800 (not double-billed 12800)", rcpt2.Items[0].BilledCostMicros)
	}

	// Call 3: 100% cache hit (prompt_tokens=1000, cached_tokens=1000 -> usage_ledger tokens record 0 uncached + 1000 cache_read).
	run3 := "01J000000000000000000ANTH3"
	req3 := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", strings.NewReader(`{"model":"anthropic/claude-3-7-sonnet","stream":false,"messages":[{"role":"user","content":"100% cached"}]}`)), ownerPrincipal())
	req3.Header.Set("Content-Type", "application/json")
	req3.Header.Set(ports.HeaderUsageRun, run3)
	rec3 := httptest.NewRecorder()
	fx.router.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("call 3 status = %d, want 200; body=%s", rec3.Code, rec3.Body.String())
	}
	rcpt3, err := fx.meter.RunReceipt(acctCtx, run3)
	if err != nil || len(rcpt3.Items) != 1 {
		t.Fatalf("run3 receipt err=%v items=%d", err, len(rcpt3.Items))
	}
	tok3 := rcpt3.Items[0].Tokens
	if tok3.UncachedInputTokens != 0 || tok3.CacheReadTokens != 1000 || tok3.InputTokens != 1000 {
		t.Fatalf("100%% cache hit tokens = %+v, want uncached=0 cache_read=1000 input=1000", tok3)
	}
}

// TestBugbot5_CatalogFiltersOutNonInferenceSKUKinds verifies that non-inference
// billing SKUs (computer, browser, mcp, routine, storage, unknown) are excluded
// fail-closed from both GET /api/v1/inference/models and model resolution.
func TestBugbot5_CatalogFiltersOutNonInferenceSKUKinds(t *testing.T) {
	fx := newTestFixture(t, fixtureOpts{initialBalance: 10_000_000})

	nonInference := []struct {
		model   string
		skuKind string
	}{
		{"hugo/computer-box-s", "computer"},
		{"hugo/browser-session", "browser"},
		{"hugo/mcp-call", "mcp"},
		{"hugo/routine-step", "routine"},
		{"hugo/blob-storage", "storage"},
		{"hugo/mystery-sku", "unknown_future_kind"},
	}
	for _, row := range nonInference {
		if err := fx.db.Exec(
			`INSERT INTO price_list (
				model, upstream_model, enabled,
				input_per_mtok_micros, output_per_mtok_micros,
				cache_read_per_mtok_micros, cache_write_per_mtok_micros,
				reasoning_per_mtok_micros, embedding_per_mtok_micros,
				unit_price_micros, unit_kind, markup_bps, sku_kind, provider,
				rate_card_version, aliases, cost_tier, supports_reasoning_effort, router_eligible
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			row.model, row.model, true,
			int64(0), int64(0),
			int64(0), int64(0),
			int64(0), int64(0),
			int64(1000), "second", 0, row.skuKind, "hugo",
			"v1", `[]`, "standard", false, false,
		).Error; err != nil {
			t.Fatalf("insert non-inference row %s: %v", row.model, err)
		}
	}

	reqList := withPrincipal(httptest.NewRequest(http.MethodGet, "/api/v1/inference/models?limit=100", nil), ownerPrincipal())
	recList := httptest.NewRecorder()
	fx.router.ServeHTTP(recList, reqList)
	if recList.Code != http.StatusOK {
		t.Fatalf("list models status = %d, want 200; body=%s", recList.Code, recList.Body.String())
	}
	var page struct {
		Items []gen.InferenceModel `json:"items"`
	}
	if err := json.Unmarshal(recList.Body.Bytes(), &page); err != nil {
		t.Fatalf("unmarshal models: %v", err)
	}
	listed := make(map[string]bool, len(page.Items))
	for _, item := range page.Items {
		listed[item.Id] = true
		if item.SkuKind == nil || !item.SkuKind.Valid() {
			t.Fatalf("model %q has invalid sku_kind: %v", item.Id, item.SkuKind)
		}
	}
	for _, row := range nonInference {
		if listed[row.model] {
			t.Fatalf("non-inference SKU %q (sku_kind=%q) leaked into /api/v1/inference/models", row.model, row.skuKind)
		}
		// Must also return 404 when targeted on POST /api/v1/inference/chat/completions.
		reqPost := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", strings.NewReader(`{"model":"`+row.model+`","messages":[{"role":"user","content":"hi"}]}`)), ownerPrincipal())
		reqPost.Header.Set("Content-Type", "application/json")
		recPost := httptest.NewRecorder()
		fx.router.ServeHTTP(recPost, reqPost)
		if recPost.Code != http.StatusNotFound {
			t.Fatalf("POST with non-inference SKU %q status = %d, want 404; body=%s", row.model, recPost.Code, recPost.Body.String())
		}
	}
}

// TestBugbot6_StagedPromptValidationOrderAndPayloadTyping verifies that:
// (a) invalid non-staged params (e.g. stream="yes") and 429 rate limits do NOT
//
//	destructively consume a single-use staged selection_id;
//
// (b) plain-text staged payloads merge as []any (not []map[string]any) and pass
//
//	validateEndpointPayload cleanly on /chat/completions;
//
// (c) {"text":"..."} staged payloads map cleanly into messages (chat) and input
//
//	(responses) without failing validation with 422.
func TestBugbot6_StagedPromptValidationOrderAndPayloadTyping(t *testing.T) {
	t.Run("validation_and_rate_limit_do_not_consume_staged_prompt", func(t *testing.T) {
		fx := newTestFixture(t, fixtureOpts{
			initialBalance: 10_000_000,
			limits: inferproxy.LimitsConfig{
				AccountRequests: 1,
				AccountWindow:   time.Second,
				AccountBurst:    1,
				KeyRequests:     10,
				KeyWindow:       time.Second,
				KeyBurst:        10,
			},
		})
		acctCtx := ports.WithAccount(context.Background(), testAcctAcme)
		selID := "01J000000000000000000STG01"
		_, err := fx.stageStore.Put(acctCtx, modelselect.StagedPrompt{
			SelectionID:    selID,
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			ConversationID: testConvID,
			ActorUserID:    testUserOwner,
			ModeRequested:  modelselect.SelectionModeCloud,
			ResolvedTarget: "cloud:hugo/fast",
			PromptPayload:  []byte(`{"messages":[{"role":"user","content":"hello ac1"}]}`),
		}, 60*time.Second)
		if err != nil {
			t.Fatalf("stage put: %v", err)
		}

		// 1. Invalid stream type -> 422 BEFORE consuming staged prompt (and before rate limit!).
		reqBadStream := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", strings.NewReader(`{"selection_id":"`+selID+`","conversation_id":"`+testConvID+`","stream":"not-a-bool"}`)), ownerPrincipal())
		reqBadStream.Header.Set("Content-Type", "application/json")
		recBadStream := httptest.NewRecorder()
		fx.router.ServeHTTP(recBadStream, reqBadStream)
		if recBadStream.Code != http.StatusUnprocessableEntity {
			t.Fatalf("bad stream status = %d, want 422; body=%s", recBadStream.Code, recBadStream.Body.String())
		}

		// 2. Exhaust the 1-burst account token bucket with GET /models.
		reqDrain := withPrincipal(httptest.NewRequest(http.MethodGet, "/api/v1/inference/models", nil), ownerPrincipal())
		recDrain := httptest.NewRecorder()
		fx.router.ServeHTTP(recDrain, reqDrain)
		if recDrain.Code != http.StatusOK {
			t.Fatalf("drain models status = %d, want 200", recDrain.Code)
		}

		// 3. Call with staged selection_id while rate-limited -> 429 WITHOUT burning selection_id!
		req429 := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", strings.NewReader(`{"selection_id":"`+selID+`","conversation_id":"`+testConvID+`"}`)), ownerPrincipal())
		req429.Header.Set("Content-Type", "application/json")
		rec429 := httptest.NewRecorder()
		fx.router.ServeHTTP(rec429, req429)
		if rec429.Code != http.StatusTooManyRequests {
			t.Fatalf("rate-limited staged status = %d, want 429; body=%s", rec429.Code, rec429.Body.String())
		}

		// 4. Advance clock so rate limit refills; staged prompt MUST still be unconsumed and succeed!
		fx.clock.Advance(2 * time.Second)
		reqOK := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", strings.NewReader(`{"selection_id":"`+selID+`","conversation_id":"`+testConvID+`"}`)), ownerPrincipal())
		reqOK.Header.Set("Content-Type", "application/json")
		recOK := httptest.NewRecorder()
		fx.router.ServeHTTP(recOK, reqOK)
		if recOK.Code != http.StatusOK {
			t.Fatalf("retry after 422/429 status = %d, want 200; body=%s", recOK.Code, recOK.Body.String())
		}
	})

	t.Run("plain_text_and_text_object_staged_payloads_pass_validation", func(t *testing.T) {
		fx := newTestFixture(t, fixtureOpts{initialBalance: 10_000_000})
		acctCtx := ports.WithAccount(context.Background(), testAcctAcme)

		// Plain text staged prompt on /chat/completions.
		selPlain := "01J000000000000000000STG02"
		_, err := fx.stageStore.Put(acctCtx, modelselect.StagedPrompt{
			SelectionID:    selPlain,
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			ConversationID: testConvID,
			ActorUserID:    testUserOwner,
			ModeRequested:  modelselect.SelectionModeCloud,
			ResolvedTarget: "cloud:hugo/fast",
			PromptPayload:  []byte("hello ac1"),
		}, 60*time.Second)
		if err != nil {
			t.Fatalf("stage put plain: %v", err)
		}
		reqPlain := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", strings.NewReader(`{"selection_id":"`+selPlain+`","conversation_id":"`+testConvID+`"}`)), ownerPrincipal())
		reqPlain.Header.Set("Content-Type", "application/json")
		recPlain := httptest.NewRecorder()
		fx.router.ServeHTTP(recPlain, reqPlain)
		if recPlain.Code != http.StatusOK {
			t.Fatalf("plain text staged chat status = %d, want 200; body=%s", recPlain.Code, recPlain.Body.String())
		}

		// {"text": "..."} staged prompt on /chat/completions.
		selTextChat := "01J000000000000000000STG03"
		_, err = fx.stageStore.Put(acctCtx, modelselect.StagedPrompt{
			SelectionID:    selTextChat,
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			ConversationID: testConvID,
			ActorUserID:    testUserOwner,
			ModeRequested:  modelselect.SelectionModeCloud,
			ResolvedTarget: "cloud:hugo/fast",
			PromptPayload:  []byte(`{"text":"hello ac1"}`),
		}, 60*time.Second)
		if err != nil {
			t.Fatalf("stage put text chat: %v", err)
		}
		reqTextChat := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", strings.NewReader(`{"selection_id":"`+selTextChat+`","conversation_id":"`+testConvID+`"}`)), ownerPrincipal())
		reqTextChat.Header.Set("Content-Type", "application/json")
		recTextChat := httptest.NewRecorder()
		fx.router.ServeHTTP(recTextChat, reqTextChat)
		if recTextChat.Code != http.StatusOK {
			t.Fatalf("text object staged chat status = %d, want 200; body=%s", recTextChat.Code, recTextChat.Body.String())
		}

		// {"text": "..."} staged prompt on /responses.
		var respForwarded []byte
		respFX := newTestFixture(t, fixtureOpts{
			initialBalance: 10_000_000,
			upstreamHandler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				respForwarded, _ = io.ReadAll(r.Body)
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("X-Request-Id", "up_staged_resp_1")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"id":"up_staged_resp_1","model":"openai/fake-fast","output":[{"type":"message","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":5,"output_tokens":3,"total_tokens":8}}`))
			}),
		})
		selTextResp := "01J000000000000000000STG04"
		_, err = respFX.stageStore.Put(acctCtx, modelselect.StagedPrompt{
			SelectionID:    selTextResp,
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			ConversationID: testConvID,
			ActorUserID:    testUserOwner,
			ModeRequested:  modelselect.SelectionModeCloud,
			ResolvedTarget: "cloud:hugo/fast",
			PromptPayload:  []byte(`{"text":"hello ac1"}`),
		}, 60*time.Second)
		if err != nil {
			t.Fatalf("stage put text responses: %v", err)
		}
		reqTextResp := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/responses", strings.NewReader(`{"selection_id":"`+selTextResp+`","conversation_id":"`+testConvID+`"}`)), ownerPrincipal())
		reqTextResp.Header.Set("Content-Type", "application/json")
		recTextResp := httptest.NewRecorder()
		respFX.router.ServeHTTP(recTextResp, reqTextResp)
		if recTextResp.Code != http.StatusOK {
			t.Fatalf("text object staged responses status = %d, want 200; body=%s", recTextResp.Code, recTextResp.Body.String())
		}
		var fwdMap map[string]any
		if err := json.Unmarshal(respForwarded, &fwdMap); err != nil {
			t.Fatalf("unmarshal forwarded responses body: %v", err)
		}
		if fwdMap["input"] != "hello ac1" {
			t.Fatalf("forwarded responses input = %#v, want %q", fwdMap["input"], "hello ac1")
		}
		if _, hasRawText := fwdMap["text"]; hasRawText {
			t.Fatalf("forwarded responses payload should not retain raw string text field: %#v", fwdMap)
		}
	})
}

// TestBugbot7_WireAppWiresRealAuditRecorderAndEmitsCrossTenantAuditRow verifies
// that WireApp constructs a real AuditRecorder from audit.chain / approvals.OpenGORM
// so cross-tenant body account_id refusals persist real audit_events rows.
func TestBugbot7_WireAppWiresRealAuditRecorderAndEmitsCrossTenantAuditRow(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "wire_audit_test.db")
	coreSt, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
	})
	if err != nil {
		t.Fatalf("open corestore sqlite: %v", err)
	}
	t.Cleanup(func() { _ = coreSt.Close() })
	if err := coreSt.Migrate(ctx); err != nil {
		t.Fatalf("migrate corestore: %v", err)
	}
	if err := inferproxy.ApplyCatalogSQLiteSchema(ctx, coreSt.DB()); err != nil {
		t.Fatalf("apply billing schema: %v", err)
	}
	if err := coreSt.DB().AutoMigrate(&approvals.AuditEvent{}); err != nil {
		t.Fatalf("automigrate audit_events: %v", err)
	}
	seedPriceRows(t, coreSt.DB())

	kek := make([]byte, 32)
	_, _ = io.ReadFull(rand.Reader, kek)
	t.Setenv("KMS_KEY_DATA", base64.StdEncoding.EncodeToString(kek))

	a := &app.App{
		Config: app.Config{
			Role:            app.RoleAPI,
			ServiceName:     "hugo-cloud-api",
			BifrostURL:      "http://127.0.0.1:18080",
			BifrostVKHeader: upstream.DefaultVKHeader,
		},
		Clock:  ports.RealClock{},
		Logger: slog.New(slog.DiscardHandler),
		Repos:  app.NewRepos(),
	}
	a.Repos.Register("core.store", coreSt)

	inferproxy.WireApp(a)
	if a.Server == nil {
		t.Fatal("WireApp did not register a.Server")
	}
	if _, ok := a.Repos.Lookup("audit.chain"); !ok {
		t.Fatal("WireApp did not wire or register audit.chain")
	}

	r := chi.NewRouter()
	gen.HandlerFromMux(a.Server, r)

	// Send cross-tenant body account_id -> must return 404 AND write an audit_events row!
	req := withPrincipal(
		httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", strings.NewReader(`{"account_id":"`+testAcctOther+`","model":"hugo/fast","messages":[{"role":"user","content":"cross tenant"}]}`)),
		ownerPrincipal(),
	)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant body account_id status = %d, want 404; body=%s", rec.Code, rec.Body.String())
	}

	var count int64
	if err := coreSt.DB().Table("audit_events").Where("account_id = ?", testAcctAcme).Count(&count).Error; err != nil {
		t.Fatalf("count audit_events: %v", err)
	}
	if count < 1 {
		t.Fatalf("audit_events count for cross-tenant refusal = %d, want >= 1", count)
	}
}

// TestBugbotRound2_StagedPromptStreamAndResponsesTextConfig verifies:
// (a) a staged prompt payload carrying "stream": true (and even "stream_options": {"include_usage": false})
//
//	re-evaluates isStream after merge, forcing stream_options.include_usage=true,
//	SSE streaming passthrough, accurate billing, and streaming 409 idempotency on replay;
//
// (b) a staged {"text": "..."} prompt on /responses maps into "input" WITHOUT
//
//	overwriting or deleting caller-supplied Responses API "text" structured-output
//	/ verbosity configuration objects.
func TestBugbotRound2_StagedPromptStreamAndResponsesTextConfig(t *testing.T) {
	t.Run("staged_stream_true_forces_include_usage_and_stream_idempotency", func(t *testing.T) {
		var (
			mu            sync.Mutex
			forwardedBody []byte
			upHits        atomic.Int64
		)
		upstreamH := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			upHits.Add(1)
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			forwardedBody = b
			mu.Unlock()
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("X-Request-Id", "up_staged_stream_1")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("data: {\"id\":\"up_staged_stream_1\",\"model\":\"openai/fake-fast\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"}}]}\n\n"))
			_, _ = w.Write([]byte("data: {\"id\":\"up_staged_stream_1\",\"model\":\"openai/fake-fast\",\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5,\"total_tokens\":15}}\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
		})

		fx := newTestFixture(t, fixtureOpts{initialBalance: 10_000_000, upstreamHandler: upstreamH})
		acctCtx := ports.WithAccount(context.Background(), testAcctAcme)

		selID := "01J000000000000000000STG10"
		_, err := fx.stageStore.Put(acctCtx, modelselect.StagedPrompt{
			SelectionID:    selID,
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			ConversationID: testConvID,
			ActorUserID:    testUserOwner,
			ModeRequested:  modelselect.SelectionModeCloud,
			ResolvedTarget: "cloud:hugo/fast",
			PromptPayload:  []byte(`{"stream":true,"stream_options":{"include_usage":false},"messages":[{"role":"user","content":"staged stream"}]}`),
		}, 60*time.Second)
		if err != nil {
			t.Fatalf("stage put: %v", err)
		}

		reqBody := `{"selection_id":"` + selID + `","conversation_id":"` + testConvID + `"}`
		req1 := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", strings.NewReader(reqBody)), ownerPrincipal())
		req1.Header.Set("Content-Type", "application/json")
		req1.Header.Set(httpx.HeaderIdempotencyKey, "idem-staged-stream-1")
		rec1 := httptest.NewRecorder()
		fx.router.ServeHTTP(rec1, req1)
		if rec1.Code != http.StatusOK {
			t.Fatalf("staged stream req1 status = %d, want 200; body=%s", rec1.Code, rec1.Body.String())
		}
		if ct := rec1.Header().Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
			t.Fatalf("staged stream Content-Type = %q, want text/event-stream", ct)
		}

		mu.Lock()
		var fwd map[string]any
		if err := json.Unmarshal(forwardedBody, &fwd); err != nil {
			mu.Unlock()
			t.Fatalf("unmarshal forwarded staged stream body: %v", err)
		}
		mu.Unlock()

		if streamVal, ok := fwd["stream"].(bool); !ok || !streamVal {
			t.Fatalf("forwarded stream = %#v, want true", fwd["stream"])
		}
		opts, ok := fwd["stream_options"].(map[string]any)
		if !ok {
			t.Fatalf("forwarded stream_options missing: %#v", fwd)
		}
		if inc, ok := opts["include_usage"].(bool); !ok || !inc {
			t.Fatalf("forwarded stream_options.include_usage = %#v, want true", opts["include_usage"])
		}

		// Reusing the same Idempotency-Key after a staged streaming request MUST return 409 Conflict.
		req2 := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", strings.NewReader(reqBody)), ownerPrincipal())
		req2.Header.Set("Content-Type", "application/json")
		req2.Header.Set(httpx.HeaderIdempotencyKey, "idem-staged-stream-1")
		rec2 := httptest.NewRecorder()
		fx.router.ServeHTTP(rec2, req2)
		if rec2.Code != http.StatusConflict {
			t.Fatalf("replayed staged stream status = %d, want 409; body=%s", rec2.Code, rec2.Body.String())
		}
		if upHits.Load() != 1 {
			t.Fatalf("upstream hits = %d, want 1", upHits.Load())
		}
	})

	t.Run("responses_preserves_caller_text_config_object_when_merging_staged_text_prompt", func(t *testing.T) {
		var (
			mu            sync.Mutex
			forwardedBody []byte
		)
		upstreamH := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			forwardedBody = b
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Request-Id", "up_staged_resp_textcfg")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"up_staged_resp_textcfg","model":"openai/fake-fast","output":[{"type":"message","content":[{"type":"output_text","text":"{\"answer\":42}"}]}],"usage":{"input_tokens":8,"output_tokens":4,"total_tokens":12}}`))
		})

		fx := newTestFixture(t, fixtureOpts{initialBalance: 10_000_000, upstreamHandler: upstreamH})
		acctCtx := ports.WithAccount(context.Background(), testAcctAcme)

		selID := "01J000000000000000000STG11"
		_, err := fx.stageStore.Put(acctCtx, modelselect.StagedPrompt{
			SelectionID:    selID,
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			ConversationID: testConvID,
			ActorUserID:    testUserOwner,
			ModeRequested:  modelselect.SelectionModeCloud,
			ResolvedTarget: "cloud:hugo/fast",
			PromptPayload:  []byte(`{"text":"return structured json"}`),
		}, 60*time.Second)
		if err != nil {
			t.Fatalf("stage put: %v", err)
		}

		reqBody := `{"selection_id":"` + selID + `","conversation_id":"` + testConvID + `","text":{"format":{"type":"json_schema","name":"answer_schema","strict":true},"verbosity":"low"}}`
		req := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/responses", strings.NewReader(reqBody)), ownerPrincipal())
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		fx.router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("responses staged text config status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}

		mu.Lock()
		var fwd map[string]any
		if err := json.Unmarshal(forwardedBody, &fwd); err != nil {
			mu.Unlock()
			t.Fatalf("unmarshal forwarded responses body: %v", err)
		}
		mu.Unlock()

		if fwd["input"] != "return structured json" {
			t.Fatalf("forwarded input = %#v, want %q", fwd["input"], "return structured json")
		}
		textCfg, ok := fwd["text"].(map[string]any)
		if !ok {
			t.Fatalf("caller Responses API text config object was lost or overwritten: %#v", fwd["text"])
		}
		if textCfg["verbosity"] != "low" {
			t.Fatalf("forwarded text.verbosity = %#v, want %q", textCfg["verbosity"], "low")
		}
		fmtObj, ok := textCfg["format"].(map[string]any)
		if !ok || fmtObj["type"] != "json_schema" || fmtObj["name"] != "answer_schema" {
			t.Fatalf("forwarded text.format mismatch: %#v", textCfg["format"])
		}
	})
}

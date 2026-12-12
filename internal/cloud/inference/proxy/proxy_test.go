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
	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	enginefake "github.com/hugo-ai/hugo/pkg/ports/engine/fake"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
	msfake "github.com/hugo-ai/hugo/pkg/ports/modelselect/fake"
)

const (
	testAcctAcme  = "01JACCTACME000000000000001"
	testAcctOther = "01JACCTOTHR000000000000002"
	testUserOwner = "01JUSEROWNR000000000000001"
	testBotAtlas  = "01JBOTATLAS000000000000001"
	testConvID    = "01JCONV0000000000000000001"
	testRunID     = "01JRUN00000000000000000001"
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
	if grok4.Provider != gen.Xai || grok4.ContextWindow == nil || *grok4.ContextWindow != 256000 {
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
	if fast.Provider != gen.Hugo || fast.InputPerMtokMicros == nil || *fast.InputPerMtokMicros != 1_000_000 {
		t.Fatalf("hugo/fast metadata mismatch: %+v", fast)
	}
	if fast.CostTier == nil || *fast.CostTier != gen.Economy {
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

		selCloud := "01JSELCLOUD000000000000001"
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

		selLocal := "01JSELLOCAL000000000000002"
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

		selExp := "01JSELEXP00000000000000003"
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

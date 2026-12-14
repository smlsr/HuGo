package billing_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/go-chi/chi/v5"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/resource"
	semconv "go.opentelemetry.io/otel/semconv/v1.37.0"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/billing/meter"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	inferbilling "github.com/hugo-ai/hugo/internal/cloud/inference/billing"
	inferproxy "github.com/hugo-ai/hugo/internal/cloud/inference/proxy"
	"github.com/hugo-ai/hugo/internal/cloud/inference/upstream"
	"github.com/hugo-ai/hugo/internal/httpx"
	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	miscfakes "github.com/hugo-ai/hugo/pkg/ports/misc/fakes"
)

const (
	acctAcme       = "01J000000000000000000ACME1"
	acctGlobex     = "01J000000000000000000G1BX2"
	userAcmeOwner  = "01J000000000000000000WNER1"
	userAcmeAdmin  = "01J00000000000000000ADMN11"
	userAcmeMember = "01J00000000000000000MMBR11"
	userAcmeViewer = "01J00000000000000000VWR011"
	userGlobexOwn  = "01J00000000000000000G10WN1"
	botAtlas       = "01J000000000000000000AT1S1"
	botScout       = "01J000000000000000000SC0T1"
	convOne        = "01J000000000000000000C0NV1"
	runOne         = "01J000000000000000000R1N01"
	rootRunOne     = "01J000000000000000000R00T1"
	webhookSecret  = "whsec_test_infer_credits_secret_value_0123456789"
)

type testClock struct {
	mu sync.RWMutex
	t  time.Time
}

func newTestClock(t time.Time) *testClock { return &testClock{t: t.UTC()} }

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

type publishedEvent struct {
	Topic   string
	Payload []byte
}

type recordingBus struct {
	mu     sync.Mutex
	events []publishedEvent
}

func (b *recordingBus) Publish(_ context.Context, topic string, payload []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.events = append(b.events, publishedEvent{
		Topic:   topic,
		Payload: append([]byte(nil), payload...),
	})
	return nil
}

type noopSub struct{ ch chan ports.BusMessage }

func (n *noopSub) Messages() <-chan ports.BusMessage { return n.ch }
func (n *noopSub) Unsubscribe() error                { close(n.ch); return nil }

func (b *recordingBus) Subscribe(_ context.Context, _ string) (ports.Subscription, error) {
	return &noopSub{ch: make(chan ports.BusMessage)}, nil
}

func (b *recordingBus) EventsByTopic(topic string) [][]byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out [][]byte
	for _, e := range b.events {
		if e.Topic == topic {
			out = append(out, append([]byte(nil), e.Payload...))
		}
	}
	return out
}

type staticSecrets map[string]string

func (s staticSecrets) Get(_ context.Context, name string) (string, error) {
	v, ok := s[name]
	if !ok {
		return "", ports.ErrNotFound
	}
	return v, nil
}

func (s staticSecrets) Put(_ context.Context, name string, value string) error {
	s[name] = value
	return nil
}

type testFixture struct {
	t           *testing.T
	coreStore   *corestore.Store
	billStore   *storebilling.Store
	meter       *meter.Meter
	provider    ports.Billing
	handler     *inferbilling.Handler
	router      chi.Router
	enforcer    *enforcer.Enforcer
	refusals    *enforcer.MemoryAuditRecorder
	bus         *recordingBus
	clock       *testClock
	logBuf      *syncBuffer
	metricRead  *sdkmetric.ManualReader
	instruments *telemetry.Instruments
}

type fixtureOpts struct {
	provider        ports.Billing
	checkoutBaseURL string
	checkoutEndpt   string
	initialAcmeBal  int64
}

func newTestFixture(t *testing.T, opts fixtureOpts) *testFixture {
	t.Helper()
	ctx := context.Background()
	clk := newTestClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))

	dbPath := filepath.Join(t.TempDir(), "billing_test.db")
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
	if err := storebilling.ApplySQLiteSchema(ctx, coreSt.DB()); err != nil {
		t.Fatalf("apply billing sqlite schema: %v", err)
	}
	if err := meter.ApplySQLiteSchema(ctx, coreSt.DB()); err != nil {
		t.Fatalf("apply meter sqlite schema: %v", err)
	}

	logBuf := &syncBuffer{}
	slogger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	billStore, err := storebilling.New(storebilling.DialectSQLite, coreSt.DB(),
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

	instruments, err := telemetry.NewInstruments(mp.Meter("github.com/hugo-ai/hugo/internal/cloud/inference/billing"))
	if err != nil {
		t.Fatalf("new instruments: %v", err)
	}

	bus := &recordingBus{}
	m, err := meter.New(billStore,
		meter.WithClock(clk),
		meter.WithLogger(slogger),
		meter.WithServiceName("hugo-cloud-api"),
		meter.WithInstruments(instruments),
		meter.WithBudgetEvents(inferbilling.NewBudgetEventBusSink(bus, nil, "hugo-cloud-api"), nil),
		meter.WithDefaultMarkupBPS(0),
	)
	if err != nil {
		t.Fatalf("new meter: %v", err)
	}

	seedPriceCatalog(t, m)

	if opts.initialAcmeBal > 0 {
		if err := billStore.BalanceLedger().Credit(ports.WithAccount(ctx, acctAcme), opts.initialAcmeBal); err != nil {
			t.Fatalf("seed acme balance: %v", err)
		}
	}

	// Real Casbin enforcer loaded directly from config/casbin/policy.csv.
	enf := newRealCasbinEnforcer(t, coreSt, clk, slogger)
	refusals := enforcer.NewMemoryAuditRecorder()

	provider := opts.provider
	if provider == nil {
		memSecrets := corefakes.NewMemorySecrets()
		if err := memSecrets.Put(ctx, inferbilling.DefaultWebhookSecretRef, webhookSecret); err != nil {
			t.Fatalf("seed webhook secret: %v", err)
		}
		provider = inferbilling.NewHMACBillingProvider(inferbilling.ProviderConfig{
			Secrets:          memSecrets,
			CheckoutBaseURL:  opts.checkoutBaseURL,
			CheckoutEndpoint: opts.checkoutEndpt,
			Clock:            clk,
		})
	}

	h, err := inferbilling.New(inferbilling.Config{
		Store:         billStore,
		Meter:         m,
		Billing:       provider,
		Enforcer:      enf,
		AuditRecorder: refusals,
		Bus:           bus,
		Instruments:   instruments,
		Logger:        slogger,
		Clock:         clk,
		ServiceName:   "hugo-cloud-api",
	})
	if err != nil {
		t.Fatalf("new billing handler: %v", err)
	}

	r := chi.NewRouter()
	r.Use(httpx.VersionHeaders)
	r.Use(httpx.RateLimit(httpx.RateLimitConfig{
		Requests: 1000,
		Window:   time.Minute,
		Clock:    clk,
	}))
	gen.HandlerFromMux(inferbilling.WrapServer(nil, h), r)

	return &testFixture{
		t:           t,
		coreStore:   coreSt,
		billStore:   billStore,
		meter:       m,
		provider:    provider,
		handler:     h,
		router:      r,
		enforcer:    enf,
		refusals:    refusals,
		bus:         bus,
		clock:       clk,
		logBuf:      logBuf,
		metricRead:  metricReader,
		instruments: instruments,
	}
}

func newRealCasbinEnforcer(t *testing.T, coreSt *corestore.Store, clk ports.Clock, l *slog.Logger) *enforcer.Enforcer {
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

	acmeDom := enforcer.DomainForAccount(acctAcme)
	for _, b := range [][2]string{
		{"user:" + userAcmeOwner, "role:owner"},
		{"user:" + userAcmeAdmin, "role:admin"},
		{"user:" + userAcmeMember, "role:member"},
		{"user:" + userAcmeViewer, "role:viewer"},
	} {
		if _, err := enf.AddGroupingPolicy(ctx, b[0], b[1], acmeDom); err != nil {
			t.Fatalf("add acme grouping policy %v: %v", b, err)
		}
	}
	globexDom := enforcer.DomainForAccount(acctGlobex)
	if _, err := enf.AddGroupingPolicy(ctx, "user:"+userGlobexOwn, "role:owner", globexDom); err != nil {
		t.Fatalf("add globex grouping policy: %v", err)
	}
	return enf
}

func seedPriceCatalog(t *testing.T, m *meter.Meter) {
	t.Helper()
	ctx := context.Background()
	eff := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	entries := []ports.PriceEntry{
		{
			Model:                   "hugo/smart",
			SKUKind:                 ports.UsageKindLLM,
			Provider:                "anthropic",
			UpstreamModel:           "claude-sonnet-4-5",
			UnitKind:                ports.UsageUnitToken,
			InputPerMTokMicros:      3_000_000,
			CacheReadPerMTokMicros:  300_000,
			CacheWritePerMTokMicros: 3_750_000,
			OutputPerMTokMicros:     15_000_000,
			ReasoningPerMTokMicros:  15_000_000,
			MarkupBPS:               1000, // 10% markup
			RateCardVersion:         "v1",
			EffectiveFrom:           eff,
			Enabled:                 true,
		},
		{
			Model:                  "openai/gpt-4.1",
			SKUKind:                ports.UsageKindLLM,
			Provider:               "openai",
			UpstreamModel:          "gpt-4.1",
			UnitKind:               ports.UsageUnitToken,
			InputPerMTokMicros:     2_000_000,
			CacheReadPerMTokMicros: 500_000,
			OutputPerMTokMicros:    8_000_000,
			MarkupBPS:              0,
			RateCardVersion:        "v1",
			EffectiveFrom:          eff,
			Enabled:                true,
		},
		{
			Model:           "compute:fly:small",
			SKUKind:         ports.UsageKindComputer,
			Provider:        "fly",
			UpstreamModel:   "compute:fly:small",
			UnitKind:        ports.UsageUnitSecond,
			UnitPriceMicros: 250,
			MarkupBPS:       0,
			RateCardVersion: "v1",
			EffectiveFrom:   eff,
			Enabled:         true,
		},
		{
			Model:           "browser:browserbase:session",
			SKUKind:         ports.UsageKindBrowser,
			Provider:        "browserbase",
			UpstreamModel:   "browser:browserbase:session",
			UnitKind:        ports.UsageUnitSecond,
			UnitPriceMicros: 500,
			MarkupBPS:       0,
			RateCardVersion: "v1",
			EffectiveFrom:   eff,
			Enabled:         true,
		},
		{
			Model:              "openai/legacy-disabled",
			SKUKind:            ports.UsageKindLLM,
			Provider:           "openai",
			UpstreamModel:      "legacy",
			UnitKind:           ports.UsageUnitToken,
			InputPerMTokMicros: 1_000_000,
			RateCardVersion:    "v1",
			EffectiveFrom:      eff,
			Enabled:            false,
		},
	}
	for _, e := range entries {
		if err := m.UpsertPrice(ctx, e); err != nil {
			t.Fatalf("seed price %s: %v", e.Model, err)
		}
	}
}

func principalFor(userID, acctID, slug, email string) enforcer.Principal {
	return enforcer.Principal{
		Subject:     "user:" + userID,
		UserID:      userID,
		AccountID:   acctID,
		AccountSlug: slug,
		Email:       email,
		AuthMethod:  "session",
	}
}

func acmeOwner() enforcer.Principal {
	return principalFor(userAcmeOwner, acctAcme, "acme", "owner@acme.test")
}

func acmeAdmin() enforcer.Principal {
	return principalFor(userAcmeAdmin, acctAcme, "acme", "admin@acme.test")
}

func acmeMember() enforcer.Principal {
	return principalFor(userAcmeMember, acctAcme, "acme", "member@acme.test")
}

func acmeViewer() enforcer.Principal {
	return principalFor(userAcmeViewer, acctAcme, "acme", "viewer@acme.test")
}

func globexOwner() enforcer.Principal {
	return principalFor(userGlobexOwn, acctGlobex, "globex", "owner@globex.test")
}

func (f *testFixture) doReq(method, path string, body []byte, p *enforcer.Principal, headers map[string]string) *httptest.ResponseRecorder {
	f.t.Helper()
	var bodyReader io.Reader
	if body != nil {
		bodyReader = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, path, bodyReader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if p != nil {
		ctx := enforcer.WithPrincipal(req.Context(), *p)
		ctx = ports.WithAccount(ctx, p.AccountID)
		req = req.WithContext(ctx)
	}
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	return rec
}

func findRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("could not locate go.mod above %s", dir)
		}
		dir = parent
	}
}

// TestAC1_PaidWebhookDeliveredTwiceCreditsBalanceOnce verifies AC-1:
// Given a paid checkout webhook, when delivered twice (and concurrently under
// -race), then the balance increases strictly once and one paid invoice exists.
func TestAC1_PaidWebhookDeliveredTwiceCreditsBalanceOnce(t *testing.T) {
	f := newTestFixture(t, fixtureOpts{})
	owner := acmeOwner()

	payload := []byte(`{
		"event_id": "evt_topup_ac1_001",
		"type": "checkout.session.completed",
		"account_id": "` + acctAcme + `",
		"checkout_session_id": "cs_test_ac1_001",
		"amount_micros": 25000000,
		"currency": "usd"
	}`)
	sig := inferbilling.SignHugoWebhook(webhookSecret, payload)

	// First delivery: credits 25,000,000 micros ($25.00).
	rec1 := f.doReq(http.MethodPost, "/api/v1/billing/webhook", payload, nil, map[string]string{
		inferbilling.HeaderHugoSignature: sig,
	})
	if rec1.Code != http.StatusOK {
		t.Fatalf("first webhook status=%d body=%s", rec1.Code, rec1.Body.String())
	}
	var res1 gen.BillingWebhookResult
	if err := json.Unmarshal(rec1.Body.Bytes(), &res1); err != nil {
		t.Fatalf("decode first webhook result: %v", err)
	}
	if !res1.Received || res1.Duplicate || res1.CreditedMicros != 25_000_000 {
		t.Fatalf("unexpected first webhook result: %+v", res1)
	}
	if res1.BalanceMicros == nil || *res1.BalanceMicros != 25_000_000 {
		t.Fatalf("expected balance_micros=25000000, got %+v", res1.BalanceMicros)
	}
	if res1.InvoiceId == nil || len(*res1.InvoiceId) != 26 {
		t.Fatalf("expected 26-char invoice_id, got %+v", res1.InvoiceId)
	}

	// Second delivery (exact duplicate): idempotent, balance unchanged.
	rec2 := f.doReq(http.MethodPost, "/api/v1/billing/webhook", payload, nil, map[string]string{
		inferbilling.HeaderHugoSignature: sig,
	})
	if rec2.Code != http.StatusOK {
		t.Fatalf("duplicate webhook status=%d body=%s", rec2.Code, rec2.Body.String())
	}
	var res2 gen.BillingWebhookResult
	if err := json.Unmarshal(rec2.Body.Bytes(), &res2); err != nil {
		t.Fatalf("decode duplicate webhook result: %v", err)
	}
	if !res2.Received || !res2.Duplicate || res2.CreditedMicros != 0 {
		t.Fatalf("expected duplicate=true credited_micros=0, got %+v", res2)
	}
	if res2.BalanceMicros == nil || *res2.BalanceMicros != 25_000_000 {
		t.Fatalf("duplicate changed balance: %+v", res2.BalanceMicros)
	}
	if res2.InvoiceId == nil || *res2.InvoiceId != *res1.InvoiceId {
		t.Fatalf("duplicate invoice_id mismatch: %v vs %v", res2.InvoiceId, res1.InvoiceId)
	}

	// Concurrent burst of 8 simultaneous deliveries of a second Stripe-signed
	// paid event: strictly one wins, total balance becomes 35,000,000 micros.
	stripePayload := []byte(`{
		"id": "evt_stripe_concurrent_002",
		"type": "checkout.session.completed",
		"created": 1797087600,
		"data": {
			"object": {
				"id": "cs_stripe_002",
				"amount_total": 1000,
				"currency": "usd",
				"metadata": {
					"account_id": "` + acctAcme + `"
				}
			}
		}
	}`)
	stripeSig := inferbilling.SignStripeWebhook(webhookSecret, f.clock.Now(), stripePayload)

	var wg sync.WaitGroup
	var creditedCount atomic.Int32
	var dupCount atomic.Int32
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := f.doReq(http.MethodPost, "/api/v1/billing/webhook", stripePayload, nil, map[string]string{
				inferbilling.HeaderStripeSignature: stripeSig,
			})
			if rec.Code != http.StatusOK {
				t.Errorf("concurrent webhook status=%d body=%s", rec.Code, rec.Body.String())
				return
			}
			var r gen.BillingWebhookResult
			if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
				t.Errorf("decode concurrent webhook: %v", err)
				return
			}
			if r.Duplicate {
				dupCount.Add(1)
			} else if r.CreditedMicros == 10_000_000 {
				creditedCount.Add(1)
			}
		}()
	}
	wg.Wait()

	if creditedCount.Load() != 1 || dupCount.Load() != 7 {
		t.Fatalf("concurrent webhook dedup failed: credited=%d duplicate=%d", creditedCount.Load(), dupCount.Load())
	}

	// Verify GET /api/v1/billing/balance and GET /api/v1/billing/invoices.
	balRec := f.doReq(http.MethodGet, "/api/v1/billing/balance", nil, &owner, nil)
	if balRec.Code != http.StatusOK {
		t.Fatalf("getBalance status=%d body=%s", balRec.Code, balRec.Body.String())
	}
	var bal gen.Balance
	if err := json.Unmarshal(balRec.Body.Bytes(), &bal); err != nil {
		t.Fatalf("decode balance: %v", err)
	}
	if bal.BalanceMicros != 35_000_000 || bal.AvailableMicros != 35_000_000 || bal.ReservedMicros != 0 {
		t.Fatalf("unexpected balance after 2 unique webhooks: %+v", bal)
	}

	invRec := f.doReq(http.MethodGet, "/api/v1/billing/invoices", nil, &owner, nil)
	if invRec.Code != http.StatusOK {
		t.Fatalf("listInvoices status=%d body=%s", invRec.Code, invRec.Body.String())
	}
	var invBody struct {
		Items []gen.Invoice `json:"items"`
	}
	if err := json.Unmarshal(invRec.Body.Bytes(), &invBody); err != nil {
		t.Fatalf("decode invoices: %v", err)
	}
	if len(invBody.Items) != 2 {
		t.Fatalf("expected 2 paid invoices, got %d (%+v)", len(invBody.Items), invBody.Items)
	}

	// Also confirm compatibility with pkg/ports/misc/fakes.NewBilling.
	fakeBilling := miscfakes.NewBilling(webhookSecret)
	f2 := newTestFixture(t, fixtureOpts{provider: fakeBilling})
	fakeSig := miscfakes.SignPayload(webhookSecret, payload)
	r1 := f2.doReq(http.MethodPost, "/api/v1/billing/webhook", payload, nil, map[string]string{
		miscfakes.DefaultSignatureHeader: fakeSig,
	})
	r2 := f2.doReq(http.MethodPost, "/api/v1/billing/webhook", payload, nil, map[string]string{
		miscfakes.DefaultSignatureHeader: fakeSig,
	})
	if r1.Code != http.StatusOK || r2.Code != http.StatusOK {
		t.Fatalf("fakes.NewBilling webhook status=%d,%d", r1.Code, r2.Code)
	}
	b2Rec := f2.doReq(http.MethodGet, "/api/v1/billing/balance", nil, &owner, nil)
	var b2 gen.Balance
	_ = json.Unmarshal(b2Rec.Body.Bytes(), &b2)
	if b2.BalanceMicros != 25_000_000 {
		t.Fatalf("fakes.NewBilling duplicate credited twice: %+v", b2)
	}
}

// TestAC2_WebhookBadSignatureReturns401AndLeavesBalanceUnchanged verifies AC-2:
// Given a webhook with a missing or bad signature, response is 401 problem+json
// and the balance and invoice ledger remain untouched (and secrets never leak).
func TestAC2_WebhookBadSignatureReturns401AndLeavesBalanceUnchanged(t *testing.T) {
	f := newTestFixture(t, fixtureOpts{initialAcmeBal: 5_000_000})
	owner := acmeOwner()

	payload := []byte(`{
		"event_id": "evt_forged_ac2",
		"type": "checkout.session.completed",
		"account_id": "` + acctAcme + `",
		"amount_micros": 99000000
	}`)

	cases := []struct {
		name    string
		headers map[string]string
	}{
		{"missing_signature", nil},
		{"wrong_secret_hugo", map[string]string{inferbilling.HeaderHugoSignature: inferbilling.SignHugoWebhook("wrong_secret", payload)}},
		{"malformed_hex", map[string]string{inferbilling.HeaderHugoSignature: "sha256=not_hex"}},
		{"wrong_secret_stripe", map[string]string{inferbilling.HeaderStripeSignature: inferbilling.SignStripeWebhook("wrong_secret", f.clock.Now(), payload)}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := f.doReq(http.MethodPost, "/api/v1/billing/webhook", payload, nil, tc.headers)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("%s: expected 401, got %d body=%s", tc.name, rec.Code, rec.Body.String())
			}
			if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/problem+json") {
				t.Fatalf("%s: expected problem+json, got %q", tc.name, ct)
			}
			var prob gen.Problem
			if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
				t.Fatalf("%s: decode problem: %v", tc.name, err)
			}
			if prob.Status != http.StatusUnauthorized {
				t.Fatalf("%s: problem.status=%d want 401", tc.name, prob.Status)
			}
		})
	}

	// Balance must still be the initial 5,000,000 micros and invoices empty.
	balRec := f.doReq(http.MethodGet, "/api/v1/billing/balance", nil, &owner, nil)
	var bal gen.Balance
	_ = json.Unmarshal(balRec.Body.Bytes(), &bal)
	if bal.BalanceMicros != 5_000_000 {
		t.Fatalf("bad webhook altered balance: got %d want 5000000", bal.BalanceMicros)
	}
	invRec := f.doReq(http.MethodGet, "/api/v1/billing/invoices", nil, &owner, nil)
	var invBody struct {
		Items []gen.Invoice `json:"items"`
	}
	_ = json.Unmarshal(invRec.Body.Bytes(), &invBody)
	if len(invBody.Items) != 0 {
		t.Fatalf("bad webhook created invoice: %+v", invBody.Items)
	}

	// Secret must NEVER appear in logs.
	if strings.Contains(f.logBuf.String(), webhookSecret) {
		t.Fatalf("webhook secret leaked into logs")
	}
}

// TestAC3_OpenAPIContractValidationAgainstRealResponses verifies AC-3:
// All 10 billing operations in api/openapi/hugo.v1.yaml are x-status: implemented
// and real HTTP responses validate strictly against the OpenAPI schema.
func TestAC3_OpenAPIContractValidationAgainstRealResponses(t *testing.T) {
	f := newTestFixture(t, fixtureOpts{initialAcmeBal: 20_000_000})
	owner := acmeOwner()

	// Seed one cloud usage row so listUsage / summary / export return real items.
	if _, err := f.meter.Record(ports.WithAccount(context.Background(), acctAcme), ports.UsageRecord{
		IdempotencyKey: "ac3-usage-1",
		Kind:           ports.UsageKindLLM,
		CallKind:       ports.CallKindTurn,
		HostedBy:       ports.HostedByHugoCloud,
		Provider:       "anthropic",
		Model:          "hugo/smart",
		BotID:          botAtlas,
		ConversationID: convOne,
		RunID:          runOne,
		RootRunID:      rootRunOne,
		Tokens: ports.TokenCounts{
			UncachedInputTokens: 1000,
			CacheReadTokens:     500,
			OutputTokens:        250,
		},
		LatencyMS: 320,
		Outcome:   ports.UsageOutcomeOK,
	}); err != nil {
		t.Fatalf("record usage for ac3: %v", err)
	}

	repoRoot := findRepoRoot(t)
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	doc, err := loader.LoadFromFile(filepath.Join(repoRoot, "api", "openapi", "hugo.v1.yaml"))
	if err != nil {
		t.Fatalf("load openapi spec: %v", err)
	}
	if err := doc.Validate(context.Background(), openapi3.DisableExamplesValidation()); err != nil {
		t.Fatalf("validate openapi spec: %v", err)
	}
	// Clear servers so kin-openapi matches httptest requests regardless of host.
	doc.Servers = nil

	// Confirm every billing operation is x-status: implemented.
	expectedOps := map[string]bool{
		"getBalance":            false,
		"listUsage":             false,
		"getUsageSummary":       false,
		"exportUsage":           false,
		"createCheckout":        false,
		"listInvoices":          false,
		"receiveBillingWebhook": false,
		"getBillingBudget":      false,
		"putBillingBudget":      false,
		"listPriceList":         false,
	}
	for _, pi := range doc.Paths.Map() {
		for _, op := range pi.Operations() {
			if _, tracked := expectedOps[op.OperationID]; tracked {
				status, _ := op.Extensions["x-status"].(string)
				if status != "implemented" {
					t.Errorf("operation %s has x-status=%q, want implemented", op.OperationID, status)
				}
				expectedOps[op.OperationID] = true
			}
		}
	}
	for opID, found := range expectedOps {
		if !found {
			t.Fatalf("billing operation %s missing from OpenAPI spec", opID)
		}
	}

	validateExchange := func(name, method, target string, body []byte, p *enforcer.Principal, hdrs map[string]string, wantStatus int) {
		t.Helper()
		var rBody io.Reader
		if body != nil {
			rBody = bytes.NewReader(body)
		}
		req := httptest.NewRequest(method, target, rBody)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		for k, v := range hdrs {
			req.Header.Set(k, v)
		}
		pi := doc.Paths.Find(req.URL.Path)
		if pi == nil {
			t.Fatalf("%s: openapi path not found for %s", name, req.URL.Path)
		}
		op := pi.GetOperation(method)
		if op == nil {
			t.Fatalf("%s: openapi operation not found for %s %s", name, method, req.URL.Path)
		}
		route := &routers.Route{
			Spec:      doc,
			Path:      req.URL.Path,
			PathItem:  pi,
			Method:    method,
			Operation: op,
		}
		reqValInput := &openapi3filter.RequestValidationInput{
			Request:    req,
			PathParams: map[string]string{},
			Route:      route,
			Options: &openapi3filter.Options{
				AuthenticationFunc: openapi3filter.NoopAuthenticationFunc,
			},
		}
		if err := openapi3filter.ValidateRequest(context.Background(), reqValInput); err != nil {
			t.Fatalf("%s: request failed openapi validation: %v", name, err)
		}

		// Execute against real billing handler.
		rec := f.doReq(method, target, body, p, hdrs)
		if rec.Code != wantStatus {
			t.Fatalf("%s: status=%d want %d body=%s", name, rec.Code, wantStatus, rec.Body.String())
		}
		respValInput := &openapi3filter.ResponseValidationInput{
			RequestValidationInput: reqValInput,
			Status:                 rec.Code,
			Header:                 rec.Header(),
			Body:                   io.NopCloser(bytes.NewReader(rec.Body.Bytes())),
			Options: &openapi3filter.Options{
				IncludeResponseStatus: true,
			},
		}
		if err := openapi3filter.ValidateResponse(context.Background(), respValInput); err != nil {
			t.Fatalf("%s: response failed openapi validation (body=%s): %v", name, rec.Body.String(), err)
		}
	}

	whPayload := []byte(`{"event_id":"evt_ac3_contract","type":"checkout.session.completed","account_id":"` + acctAcme + `","amount_micros":5000000}`)
	whSig := inferbilling.SignHugoWebhook(webhookSecret, whPayload)

	validateExchange("getBalance", http.MethodGet, "/api/v1/billing/balance", nil, &owner, nil, http.StatusOK)
	validateExchange("listUsage", http.MethodGet, "/api/v1/billing/usage?hosted_by=hugo_cloud", nil, &owner, nil, http.StatusOK)
	validateExchange("getUsageSummary", http.MethodGet, "/api/v1/billing/usage/summary?group_by=model", nil, &owner, nil, http.StatusOK)
	validateExchange("exportUsage_json", http.MethodGet, "/api/v1/billing/usage/export?format=json", nil, &owner, nil, http.StatusOK)
	validateExchange("exportUsage_csv", http.MethodGet, "/api/v1/billing/usage/export?format=csv", nil, &owner, nil, http.StatusOK)
	validateExchange("createCheckout", http.MethodPost, "/api/v1/billing/checkout",
		[]byte(`{"amount_micros":10000000,"currency":"usd","success_url":"https://hugo.localtest.me/portal/billing"}`),
		&owner, map[string]string{httpx.HeaderIdempotencyKey: "ac3-chk-1"}, http.StatusOK)
	validateExchange("receiveBillingWebhook", http.MethodPost, "/api/v1/billing/webhook",
		whPayload, nil, map[string]string{inferbilling.HeaderHugoSignature: whSig}, http.StatusOK)
	validateExchange("listInvoices", http.MethodGet, "/api/v1/billing/invoices", nil, &owner, nil, http.StatusOK)
	validateExchange("putBillingBudget", http.MethodPut, "/api/v1/billing/budget",
		[]byte(`{"monthly_limit_micros":500000000,"alert_threshold_pct":80,"hard_stop_enabled":false,"base_version":0}`),
		&owner, nil, http.StatusOK)
	validateExchange("getBillingBudget", http.MethodGet, "/api/v1/billing/budget", nil, &owner, nil, http.StatusOK)
	validateExchange("listPriceList", http.MethodGet, "/api/v1/billing/price-list", nil, &owner, nil, http.StatusOK)
}

// TestAC4_CasbinAllowOwnerAndAdminOnBilling verifies AC-4:
// Seeded owner@acme.test (and admin@acme.test) are allowed by Casbin on
// billing:admin and billing:read, and Idempotency-Key replays cleanly.
func TestAC4_CasbinAllowOwnerAndAdminOnBilling(t *testing.T) {
	var checkoutCalls atomic.Int32
	fakeCheckoutSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := checkoutCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":  "cs_fake_http_" + string(rune('0'+n)),
			"url": "https://hugo-fakes.local/checkout/cs_fake_http_" + string(rune('0'+n)),
		})
	}))
	defer fakeCheckoutSrv.Close()

	f := newTestFixture(t, fixtureOpts{checkoutEndpt: fakeCheckoutSrv.URL})
	owner := acmeOwner()
	admin := acmeAdmin()

	body := []byte(`{"amount_micros":15000000,"currency":"usd"}`)

	// Owner creates checkout with Idempotency-Key.
	rec1 := f.doReq(http.MethodPost, "/api/v1/billing/checkout", body, &owner, map[string]string{
		httpx.HeaderIdempotencyKey: "chk-idem-ac4",
	})
	if rec1.Code != http.StatusOK {
		t.Fatalf("owner createCheckout status=%d body=%s", rec1.Code, rec1.Body.String())
	}
	var s1 gen.CheckoutSession
	if err := json.Unmarshal(rec1.Body.Bytes(), &s1); err != nil {
		t.Fatalf("decode checkout session: %v", err)
	}
	if s1.Id != "cs_fake_http_1" || s1.AmountMicros != 15_000_000 || s1.Currency != "usd" {
		t.Fatalf("unexpected checkout session: %+v", s1)
	}

	// Same Idempotency-Key + same body replays without hitting provider again.
	rec2 := f.doReq(http.MethodPost, "/api/v1/billing/checkout", body, &owner, map[string]string{
		httpx.HeaderIdempotencyKey: "chk-idem-ac4",
	})
	if rec2.Code != http.StatusOK || rec2.Body.String() != rec1.Body.String() {
		t.Fatalf("idempotent replay mismatch: status=%d body=%s", rec2.Code, rec2.Body.String())
	}
	if checkoutCalls.Load() != 1 {
		t.Fatalf("expected provider called once, got %d", checkoutCalls.Load())
	}

	// Same Idempotency-Key + different payload -> 409 conflict.
	conflictRec := f.doReq(http.MethodPost, "/api/v1/billing/checkout",
		[]byte(`{"amount_micros":99000000,"currency":"usd"}`), &owner, map[string]string{
			httpx.HeaderIdempotencyKey: "chk-idem-ac4",
		})
	if conflictRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 conflict on idempotency mismatch, got %d body=%s", conflictRec.Code, conflictRec.Body.String())
	}

	// Admin also allowed by Casbin on billing:admin and billing:read.
	adminBudget := f.doReq(http.MethodPut, "/api/v1/billing/budget",
		[]byte(`{"monthly_limit_micros":200000000,"alert_threshold_pct":75,"base_version":0}`), &admin, nil)
	if adminBudget.Code != http.StatusOK {
		t.Fatalf("admin putBillingBudget status=%d body=%s", adminBudget.Code, adminBudget.Body.String())
	}
	adminBal := f.doReq(http.MethodGet, "/api/v1/billing/balance", nil, &admin, nil)
	if adminBal.Code != http.StatusOK {
		t.Fatalf("admin getBalance status=%d body=%s", adminBal.Code, adminBal.Body.String())
	}
}

// TestAC5_CasbinDenyMember403AndCrossTenantGlobex404 verifies AC-5:
// Seeded member@acme.test receives 403 problem+json `forbidden` (never logging
// email), and owner@globex.test addressing acme billing receives 404 (no leak).
func TestAC5_CasbinDenyMember403AndCrossTenantGlobex404(t *testing.T) {
	f := newTestFixture(t, fixtureOpts{initialAcmeBal: 42_000_000})
	owner := acmeOwner()
	member := acmeMember()
	viewer := acmeViewer()
	globex := globexOwner()

	// Seed an acme per-bot budget + paid invoice so we verify zero leakage to globex.
	putAcmeBot := f.doReq(http.MethodPut, "/api/v1/billing/budget",
		[]byte(`{"bot_id":"`+botAtlas+`","monthly_limit_micros":100000000,"alert_threshold_pct":80,"base_version":0}`),
		&owner, nil)
	if putAcmeBot.Code != http.StatusOK {
		t.Fatalf("seed acme bot budget: %d %s", putAcmeBot.Code, putAcmeBot.Body.String())
	}

	// member@acme.test and viewer@acme.test denied on billing:admin and billing:read -> 403.
	denyChecks := []struct {
		name      string
		principal enforcer.Principal
		method    string
		path      string
		body      []byte
	}{
		{"member_checkout", member, http.MethodPost, "/api/v1/billing/checkout", []byte(`{"amount_micros":1000000}`)},
		{"member_put_budget", member, http.MethodPut, "/api/v1/billing/budget", []byte(`{"monthly_limit_micros":1000000,"base_version":0}`)},
		{"member_balance", member, http.MethodGet, "/api/v1/billing/balance", nil},
		{"member_usage", member, http.MethodGet, "/api/v1/billing/usage", nil},
		{"viewer_summary", viewer, http.MethodGet, "/api/v1/billing/usage/summary", nil},
		{"viewer_export", viewer, http.MethodGet, "/api/v1/billing/usage/export", nil},
	}
	for _, tc := range denyChecks {
		t.Run(tc.name, func(t *testing.T) {
			rec := f.doReq(tc.method, tc.path, tc.body, &tc.principal, nil)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("%s: expected 403, got %d body=%s", tc.name, rec.Code, rec.Body.String())
			}
			var prob gen.Problem
			if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
				t.Fatalf("%s: decode problem: %v", tc.name, err)
			}
			if prob.Code != httpx.CodeForbidden {
				t.Fatalf("%s: expected code=forbidden, got %q", tc.name, prob.Code)
			}
		})
	}

	// Unauthenticated caller gets 401.
	unauth := f.doReq(http.MethodGet, "/api/v1/billing/balance", nil, nil, nil)
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauthenticated, got %d", unauth.Code)
	}

	// Cross-tenant: owner@globex.test addressing acme via header, query, body, or acme's bot_id -> 404.
	crossChecks := []struct {
		name   string
		method string
		path   string
		body   []byte
		hdrs   map[string]string
	}{
		{"header_acme_balance", http.MethodGet, "/api/v1/billing/balance", nil, map[string]string{enforcer.HeaderTargetAccount: "acme"}},
		{"header_acme_ulid_checkout", http.MethodPost, "/api/v1/billing/checkout", []byte(`{"amount_micros":1000000}`), map[string]string{enforcer.HeaderTargetAccount: acctAcme}},
		{"query_acme_usage", http.MethodGet, "/api/v1/billing/usage?account_id=" + acctAcme, nil, nil},
		{"body_acme_checkout", http.MethodPost, "/api/v1/billing/checkout", []byte(`{"account_id":"` + acctAcme + `","amount_micros":1000000}`), nil},
		{"cross_tenant_bot_budget_get", http.MethodGet, "/api/v1/billing/budget?bot_id=" + botAtlas, nil, nil},
		{"cross_tenant_bot_budget_put", http.MethodPut, "/api/v1/billing/budget", []byte(`{"bot_id":"` + botAtlas + `","monthly_limit_micros":1000,"base_version":0}`), nil},
		{"cross_tenant_bot_usage", http.MethodGet, "/api/v1/billing/usage?bot_id=" + botAtlas, nil, nil},
	}
	for _, tc := range crossChecks {
		t.Run(tc.name, func(t *testing.T) {
			rec := f.doReq(tc.method, tc.path, tc.body, &globex, tc.hdrs)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("%s: expected 404, got %d body=%s", tc.name, rec.Code, rec.Body.String())
			}
			var prob gen.Problem
			if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
				t.Fatalf("%s: decode problem: %v", tc.name, err)
			}
			if prob.Code != httpx.CodeNotFound {
				t.Fatalf("%s: expected code=not_found, got %q", tc.name, prob.Code)
			}
		})
	}

	// Globex's own balance is 0 (isolated from acme's 42M micros).
	gBal := f.doReq(http.MethodGet, "/api/v1/billing/balance", nil, &globex, nil)
	if gBal.Code != http.StatusOK {
		t.Fatalf("globex own balance status=%d", gBal.Code)
	}
	var bal gen.Balance
	_ = json.Unmarshal(gBal.Body.Bytes(), &bal)
	if bal.BalanceMicros != 0 {
		t.Fatalf("globex saw non-zero balance: %+v", bal)
	}

	// Refusal logs must NEVER contain email addresses.
	logs := f.logBuf.String()
	for _, email := range []string{"member@acme.test", "viewer@acme.test", "owner@globex.test"} {
		if strings.Contains(logs, email) {
			t.Fatalf("auth refusal log leaked email %q", email)
		}
	}
	if len(f.refusals.Events()) == 0 {
		t.Fatalf("expected cross-tenant refusal audit entries to be recorded")
	}
}

// TestAC6_VerifyBalanceFlowAndCloudVsBYOKSeparation verifies AC-6 plus the
// platform_managed vs tenant_byok billing separation invariant.
func TestAC6_VerifyBalanceFlowAndCloudVsBYOKSeparation(t *testing.T) {
	f := newTestFixture(t, fixtureOpts{initialAcmeBal: 50_000_000})
	owner := acmeOwner()
	acctCtx := ports.WithAccount(context.Background(), acctAcme)

	// 1. Platform-managed (hugo_cloud) inference call debits credit balance.
	cloudRow, err := f.meter.SettleInference(acctCtx, 0, ports.UsageRecord{
		IdempotencyKey: "ac6-cloud-1",
		Kind:           ports.UsageKindLLM,
		CallKind:       ports.CallKindTurn,
		HostedBy:       ports.HostedByHugoCloud,
		Provider:       "anthropic",
		Model:          "hugo/smart",
		BotID:          botAtlas,
		RunID:          runOne,
		RootRunID:      rootRunOne,
		Tokens: ports.TokenCounts{
			UncachedInputTokens: 100_000, // 300,000 micros
			CacheReadTokens:     100_000, //  30,000 micros
			CacheWriteTokens:    100_000, // 375,000 micros
			OutputTokens:        10_000,  // 150,000 micros
			ReasoningTokens:     10_000,  // 150,000 micros
		},
		LatencyMS: 450,
		Outcome:   ports.UsageOutcomeOK,
	})
	if err != nil {
		t.Fatalf("settle cloud usage: %v", err)
	}
	if cloudRow.BilledCostMicros <= 0 {
		t.Fatalf("expected positive billed cost on hugo_cloud, got %+v", cloudRow)
	}

	// 2. Tenant BYOK call records full tokens + estimated provider cost, $0 cloud charge, 0 debit.
	byokRow, err := f.meter.Record(acctCtx, ports.UsageRecord{
		IdempotencyKey: "ac6-byok-1",
		Kind:           ports.UsageKindLLM,
		CallKind:       ports.CallKindSubagent,
		HostedBy:       ports.HostedByBYOK,
		Provider:       "openai",
		Model:          "openai/gpt-4.1",
		BotID:          botScout,
		RunID:          runOne,
		RootRunID:      rootRunOne,
		Tokens: ports.TokenCounts{
			InputTokens:     200_000,
			CacheReadTokens: 50_000, // inclusive OpenAI shape -> 150k uncached + 50k cached
			OutputTokens:    50_000,
		},
		LatencyMS: 210,
		Outcome:   ports.UsageOutcomeOK,
	})
	if err != nil {
		t.Fatalf("record byok usage: %v", err)
	}
	if byokRow.BilledCostMicros != 0 || byokRow.EstimatedProviderCostMicros <= 0 {
		t.Fatalf("unexpected byok costing: %+v", byokRow)
	}

	// 3. Local call records $0 cloud charge and 0 balance debit.
	localRow, err := f.meter.Record(acctCtx, ports.UsageRecord{
		IdempotencyKey: "ac6-local-1",
		Kind:           ports.UsageKindLLM,
		CallKind:       ports.CallKindUpkeep,
		HostedBy:       ports.HostedByLocal,
		Provider:       "ollama",
		Model:          "llama3.3",
		BotID:          botAtlas,
		Tokens: ports.TokenCounts{
			InputTokens:  5_000,
			OutputTokens: 1_000,
		},
		LatencyMS: 90,
		Outcome:   ports.UsageOutcomeOK,
	})
	if err != nil {
		t.Fatalf("record local usage: %v", err)
	}
	if localRow.BilledCostMicros != 0 {
		t.Fatalf("expected 0 billed cost on local, got %+v", localRow)
	}

	// Balance only debited by cloudRow.BilledCostMicros.
	balRec := f.doReq(http.MethodGet, "/api/v1/billing/balance", nil, &owner, nil)
	if balRec.Code != http.StatusOK {
		t.Fatalf("getBalance status=%d body=%s", balRec.Code, balRec.Body.String())
	}
	var bal gen.Balance
	_ = json.Unmarshal(balRec.Body.Bytes(), &bal)
	wantBal := int64(50_000_000) - cloudRow.BilledCostMicros
	if bal.BalanceMicros != wantBal {
		t.Fatalf("balance=%d want %d (BYOK/local must never debit)", bal.BalanceMicros, wantBal)
	}
	if bal.MonthlyCloudSpendMicros == nil || *bal.MonthlyCloudSpendMicros != cloudRow.BilledCostMicros {
		t.Fatalf("monthly_cloud_spend_micros=%v want %d", bal.MonthlyCloudSpendMicros, cloudRow.BilledCostMicros)
	}

	// Checkout explicitly rejects tenant_byok billing mode with 422 pointer.
	byokChk := f.doReq(http.MethodPost, "/api/v1/billing/checkout",
		[]byte(`{"amount_micros":5000000,"billing_mode":"tenant_byok"}`), &owner, nil)
	if byokChk.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for tenant_byok checkout, got %d body=%s", byokChk.Code, byokChk.Body.String())
	}
	var prob gen.Problem
	_ = json.Unmarshal(byokChk.Body.Bytes(), &prob)
	if prob.Pointer == nil || *prob.Pointer != "/billing_mode" {
		t.Fatalf("expected pointer /billing_mode, got %+v", prob)
	}
}

// TestAC7_CR012UsageSummaryExportBudgetsPriceListAndReconciliation verifies AC-7
// plus CR-012 ACs (summary grouping, CSV/JSON export, budget optimistic versioning
// and threshold/exceeded events, price-list filters, nightly reconciliation pass
// & alert vectors, OTel drift metric without entity IDs, and WireApp).
func TestAC7_CR012UsageSummaryExportBudgetsPriceListAndReconciliation(t *testing.T) {
	f := newTestFixture(t, fixtureOpts{initialAcmeBal: 100_000_000})
	owner := acmeOwner()
	acctCtx := ports.WithAccount(context.Background(), acctAcme)

	day1 := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	day2 := time.Date(2026, 12, 12, 11, 0, 0, 0, time.UTC)

	// Record HUGO Cloud LLM, BYOK LLM, local LLM, and HUGO Cloud computer + browser usage.
	_, err := f.meter.Record(acctCtx, ports.UsageRecord{
		IdempotencyKey: "cr12-cloud-llm",
		At:             day1,
		Kind:           ports.UsageKindLLM,
		CallKind:       ports.CallKindTurn,
		HostedBy:       ports.HostedByHugoCloud,
		Provider:       "openai",
		Model:          "openai/gpt-4.1",
		BotID:          botAtlas,
		RunID:          runOne,
		RootRunID:      rootRunOne,
		Tokens: ports.TokenCounts{
			InputTokens:  500_000, // 500k * 2M/1M = 1,000,000 micros exact
			OutputTokens: 0,
		},
		LatencyMS: 180,
		Outcome:   ports.UsageOutcomeOK,
	})
	if err != nil {
		t.Fatalf("record cr12 cloud llm: %v", err)
	}
	_, err = f.meter.Record(acctCtx, ports.UsageRecord{
		IdempotencyKey: "cr12-cloud-compute",
		At:             day1.Add(time.Hour),
		Kind:           ports.UsageKindComputer,
		CallKind:       ports.CallKindResource,
		HostedBy:       ports.HostedByHugoCloud,
		Provider:       "fly",
		SKU:            "compute:fly:small",
		UnitKind:       ports.UsageUnitSecond,
		Seconds:        4000, // 4000 * 250 = 1,000,000 micros exact
		BotID:          botAtlas,
		Outcome:        ports.UsageOutcomeOK,
	})
	if err != nil {
		t.Fatalf("record cr12 cloud compute: %v", err)
	}
	_, err = f.meter.Record(acctCtx, ports.UsageRecord{
		IdempotencyKey: "cr12-cloud-browser",
		At:             day1.Add(2 * time.Hour),
		Kind:           ports.UsageKindBrowser,
		CallKind:       ports.CallKindResource,
		HostedBy:       ports.HostedByHugoCloud,
		Provider:       "browserbase",
		SKU:            "browser:browserbase:session",
		UnitKind:       ports.UsageUnitSecond,
		Seconds:        1000, // 1000 * 500 = 500,000 micros
		BotID:          botAtlas,
		Outcome:        ports.UsageOutcomeOK,
	})
	if err != nil {
		t.Fatalf("record cr12 cloud browser: %v", err)
	}
	_, err = f.meter.Record(acctCtx, ports.UsageRecord{
		IdempotencyKey: "cr12-byok-llm",
		At:             day2,
		Kind:           ports.UsageKindLLM,
		CallKind:       ports.CallKindAutoReview,
		HostedBy:       ports.HostedByBYOK,
		Provider:       "openai",
		Model:          "openai/gpt-4.1",
		BotID:          botScout,
		Tokens: ports.TokenCounts{
			InputTokens:     300_000,
			CacheReadTokens: 100_000,
			OutputTokens:    25_000,
		},
		LatencyMS: 120,
		Outcome:   ports.UsageOutcomeOK,
	})
	if err != nil {
		t.Fatalf("record cr12 byok llm: %v", err)
	}
	_, err = f.meter.Record(acctCtx, ports.UsageRecord{
		IdempotencyKey: "cr12-local-llm",
		At:             day2.Add(time.Minute),
		Kind:           ports.UsageKindLLM,
		CallKind:       ports.CallKindCompaction,
		HostedBy:       ports.HostedByLocal,
		Provider:       "ollama",
		Model:          "=CMD|formula-test",
		BotID:          botAtlas,
		Tokens:         ports.TokenCounts{InputTokens: 1000, OutputTokens: 200},
		Outcome:        ports.UsageOutcomeOK,
	})
	if err != nil {
		t.Fatalf("record cr12 local llm: %v", err)
	}

	// 1. Filtered listUsage (billing_mode=tenant_byok alias + pagination).
	byokList := f.doReq(http.MethodGet, "/api/v1/billing/usage?billing_mode=tenant_byok", nil, &owner, nil)
	if byokList.Code != http.StatusOK {
		t.Fatalf("listUsage byok status=%d body=%s", byokList.Code, byokList.Body.String())
	}
	var listResp struct {
		Items      []gen.RunUsageItem `json:"items"`
		NextCursor *string            `json:"next_cursor"`
	}
	_ = json.Unmarshal(byokList.Body.Bytes(), &listResp)
	if len(listResp.Items) != 1 || listResp.Items[0].HostedBy != "byok" || listResp.Items[0].BilledCostMicros != 0 || listResp.Items[0].EstimatedProviderCostMicros <= 0 {
		t.Fatalf("unexpected byok listUsage response: %+v", listResp.Items)
	}

	// Pagination across all 5 rows with limit=2.
	p1 := f.doReq(http.MethodGet, "/api/v1/billing/usage?limit=2", nil, &owner, nil)
	var page1 struct {
		Items      []gen.RunUsageItem `json:"items"`
		NextCursor *string            `json:"next_cursor"`
	}
	_ = json.Unmarshal(p1.Body.Bytes(), &page1)
	if len(page1.Items) != 2 || page1.NextCursor == nil || *page1.NextCursor == "" {
		t.Fatalf("expected 2 items + next_cursor, got %+v", page1)
	}
	if !strings.Contains(p1.Header().Get("Link"), `rel="next"`) {
		t.Fatalf("expected Link rel=next header, got %q", p1.Header().Get("Link"))
	}

	// 2. getUsageSummary grouped by hosted_by, model, and day.
	sumRec := f.doReq(http.MethodGet, "/api/v1/billing/usage/summary?group_by=hosted_by", nil, &owner, nil)
	if sumRec.Code != http.StatusOK {
		t.Fatalf("getUsageSummary status=%d body=%s", sumRec.Code, sumRec.Body.String())
	}
	var sum gen.UsageSummary
	_ = json.Unmarshal(sumRec.Body.Bytes(), &sum)
	if sum.CloudBilledMicros != 2_500_000 {
		t.Fatalf("cloud_billed_micros=%d want 2500000", sum.CloudBilledMicros)
	}
	if sum.ByokEstimatedMicros <= 0 || sum.LocalEvents != 1 || sum.TotalEvents != 5 {
		t.Fatalf("unexpected summary split: %+v", sum)
	}
	daySumRec := f.doReq(http.MethodGet, "/api/v1/billing/usage/summary?group_by=day&billing_mode=platform_managed", nil, &owner, nil)
	if daySumRec.Code != http.StatusOK {
		t.Fatalf("day summary status=%d body=%s", daySumRec.Code, daySumRec.Body.String())
	}
	var daySum gen.UsageSummary
	_ = json.Unmarshal(daySumRec.Body.Bytes(), &daySum)
	if len(daySum.Groups) != 1 || daySum.Groups[0].Key != "2026-12-11" || daySum.Groups[0].BilledCostMicros != 2_500_000 {
		t.Fatalf("unexpected day summary: %+v", daySum.Groups)
	}

	// 3. exportUsage (CSV with formula neutralization + JSON).
	csvRec := f.doReq(http.MethodGet, "/api/v1/billing/usage/export?format=csv", nil, &owner, nil)
	if csvRec.Code != http.StatusOK || !strings.Contains(csvRec.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("export csv status=%d ct=%q", csvRec.Code, csvRec.Header().Get("Content-Type"))
	}
	csvRows, err := csv.NewReader(bytes.NewReader(csvRec.Body.Bytes())).ReadAll()
	if err != nil {
		t.Fatalf("parse exported csv: %v", err)
	}
	if len(csvRows) != 6 { // 1 header + 5 rows
		t.Fatalf("expected 6 csv rows, got %d", len(csvRows))
	}
	if !strings.Contains(csvRec.Body.String(), "'=CMD|formula-test") {
		t.Fatalf("expected CSV formula injection neutralization on model cell")
	}

	jsonExpRec := f.doReq(http.MethodGet, "/api/v1/billing/usage/export?format=json", nil, &owner, nil)
	if jsonExpRec.Code != http.StatusOK {
		t.Fatalf("export json status=%d body=%s", jsonExpRec.Code, jsonExpRec.Body.String())
	}
	var exp gen.UsageExport
	_ = json.Unmarshal(jsonExpRec.Body.Bytes(), &exp)
	if exp.Count != 5 || len(exp.Items) != 5 {
		t.Fatalf("unexpected json export: count=%d len=%d", exp.Count, len(exp.Items))
	}

	// 4. Budget optimistic versioning + usage.budget.threshold / usage.budget.exceeded events.
	bCreate := f.doReq(http.MethodPut, "/api/v1/billing/budget",
		[]byte(`{"monthly_limit_micros":3000000,"alert_threshold_pct":80,"hard_stop_enabled":false,"base_version":0}`),
		&owner, nil)
	if bCreate.Code != http.StatusOK {
		t.Fatalf("create budget status=%d body=%s", bCreate.Code, bCreate.Body.String())
	}
	var b1 gen.UsageBudget
	_ = json.Unmarshal(bCreate.Body.Bytes(), &b1)
	if b1.Version != 1 || b1.LastAlertPeriod == nil || *b1.LastAlertPeriod != "2026-12" {
		t.Fatalf("expected v1 and threshold marked for 2026-12 (spend 2.5M >= 80%% of 3M), got %+v", b1)
	}
	threshEvents := f.bus.EventsByTopic("usage.budget.threshold")
	if len(threshEvents) != 1 {
		t.Fatalf("expected 1 usage.budget.threshold event, got %d", len(threshEvents))
	}
	envT, evT, err := gen.DecodeEventEnvelope(threshEvents[0])
	if err != nil || envT.Type != "usage.budget.threshold" {
		t.Fatalf("decode threshold envelope failed: %v %+v", err, envT)
	}
	if _, ok := evT.(*gen.UsageBudgetThresholdEvent); !ok {
		t.Fatalf("expected *gen.UsageBudgetThresholdEvent, got %T", evT)
	}

	// Stale version update -> 409 conflict.
	stale := f.doReq(http.MethodPut, "/api/v1/billing/budget",
		[]byte(`{"monthly_limit_micros":2000000,"alert_threshold_pct":80,"hard_stop_enabled":true,"base_version":0}`),
		&owner, nil)
	if stale.Code != http.StatusConflict {
		t.Fatalf("expected 409 on stale base_version, got %d body=%s", stale.Code, stale.Body.String())
	}

	// Valid v1 -> v2 lowering cap to 2,000,000 (below 2,500,000 spend) fires usage.budget.exceeded
	// without re-emitting usage.budget.threshold for the same month.
	bUpdate := f.doReq(http.MethodPut, "/api/v1/billing/budget",
		[]byte(`{"monthly_limit_micros":2000000,"alert_threshold_pct":80,"hard_stop_enabled":true,"base_version":1}`),
		&owner, nil)
	if bUpdate.Code != http.StatusOK {
		t.Fatalf("update budget v1->v2 status=%d body=%s", bUpdate.Code, bUpdate.Body.String())
	}
	if len(f.bus.EventsByTopic("usage.budget.threshold")) != 1 {
		t.Fatalf("threshold alert must fire at most once per month")
	}
	excEvents := f.bus.EventsByTopic("usage.budget.exceeded")
	if len(excEvents) != 1 {
		t.Fatalf("expected 1 usage.budget.exceeded event, got %d", len(excEvents))
	}
	if _, evE, err := gen.DecodeEventEnvelope(excEvents[0]); err != nil {
		t.Fatalf("decode exceeded envelope failed: %v", err)
	} else if _, ok := evE.(*gen.UsageBudgetExceededEvent); !ok {
		t.Fatalf("expected *gen.UsageBudgetExceededEvent, got %T", evE)
	}

	// 5. listPriceList filtering (enabled only vs include_disabled + sku_kind + provider).
	plRec := f.doReq(http.MethodGet, "/api/v1/billing/price-list?sku_kind=llm&provider=openai", nil, &owner, nil)
	if plRec.Code != http.StatusOK {
		t.Fatalf("listPriceList status=%d body=%s", plRec.Code, plRec.Body.String())
	}
	var plBody struct {
		Items []gen.PriceListEntry `json:"items"`
	}
	_ = json.Unmarshal(plRec.Body.Bytes(), &plBody)
	if len(plBody.Items) != 1 || plBody.Items[0].Model != "openai/gpt-4.1" {
		t.Fatalf("expected 1 enabled openai llm entry, got %+v", plBody.Items)
	}
	plAll := f.doReq(http.MethodGet, "/api/v1/billing/price-list?sku_kind=llm&provider=openai&include_disabled=true", nil, &owner, nil)
	_ = json.Unmarshal(plAll.Body.Bytes(), &plBody)
	if len(plBody.Items) != 2 {
		t.Fatalf("expected 2 openai llm entries with include_disabled=true, got %d", len(plBody.Items))
	}

	// 6. Nightly reconciliation matching fixtures/data/billing/usage_vectors.json:
	// - llm: ledger=1,000,000 vs Bifrost upstream=1,005,000 -> 50 bps (<= 100 bps, PASS)
	// - computer: ledger=1,000,000 vs provider=1,025,000 -> 244 bps (> 100 bps, ALERT)
	// - browser: ledger=500,000 vs provider=500,000 -> 0 bps (PASS)
	const bifrostAdminKey = "bifrost-admin-key-test-123456"
	wantBasicAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte(upstream.DefaultAdminUsername+":"+bifrostAdminKey))
	bifrostAdminSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/admin/usage" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != wantBasicAuth {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"items": []inferbilling.UpstreamUsageTotal{
				{AccountID: acctAcme, Kind: ports.UsageKindLLM, UpstreamMicros: 1_005_000, Source: "bifrost"},
			},
		})
	}))
	defer bifrostAdminSrv.Close()

	reconSecrets := corefakes.NewMemorySecrets()
	if err := reconSecrets.Put(context.Background(), upstream.DefaultAdminKeySecretRef, bifrostAdminKey); err != nil {
		t.Fatalf("seed bifrost admin key: %v", err)
	}

	var alerts []inferbilling.ReconciliationResult
	recon, err := inferbilling.NewReconciler(inferbilling.ReconcileConfig{
		Store: f.billStore,
		Meter: f.meter,
		Fetcher: inferbilling.CompositeTotalsFetcher{
			Fetchers: []inferbilling.UpstreamTotalsFetcher{
				&inferbilling.BifrostTotalsClient{
					BaseURL: bifrostAdminSrv.URL,
					Secrets: reconSecrets,
				},
				inferbilling.UpstreamTotalsFetcherFunc(func(_ context.Context, _, _ time.Time) ([]inferbilling.UpstreamUsageTotal, error) {
					return []inferbilling.UpstreamUsageTotal{
						{AccountID: acctAcme, Kind: ports.UsageKindComputer, UpstreamMicros: 1_025_000, Source: "fly"},
						{AccountID: acctAcme, Kind: ports.UsageKindBrowser, UpstreamMicros: 500_000, Source: "browserbase"},
					}, nil
				}),
			},
		},
		Bus: f.bus,
		AlertSink: inferbilling.ReconciliationAlertSinkFunc(func(_ context.Context, res inferbilling.ReconciliationResult) error {
			alerts = append(alerts, res)
			return nil
		}),
		Instruments: f.instruments,
		Clock:       f.clock,
		Logger:      slog.New(slog.NewJSONHandler(f.logBuf, nil)),
		ServiceName: "hugo-cloud-scheduler",
	})
	if err != nil {
		t.Fatalf("new reconciler: %v", err)
	}

	report, err := recon.ReconcilePreviousDay(context.Background())
	if err != nil {
		t.Fatalf("ReconcilePreviousDay: %v", err)
	}
	if report.Period != "2026-12-11" || report.ThresholdBPS != 100 || report.AlertsRaised != 1 {
		t.Fatalf("unexpected recon report: %+v", report)
	}
	byKind := make(map[ports.UsageKind]inferbilling.ReconciliationResult)
	for _, r := range report.Results {
		byKind[r.Kind] = r
	}
	if byKind[ports.UsageKindLLM].DriftBPS != 50 || byKind[ports.UsageKindLLM].AlertRaised {
		t.Fatalf("llm recon vector mismatch: %+v", byKind[ports.UsageKindLLM])
	}
	if byKind[ports.UsageKindComputer].DriftBPS != 244 || !byKind[ports.UsageKindComputer].AlertRaised {
		t.Fatalf("computer recon vector mismatch: %+v", byKind[ports.UsageKindComputer])
	}
	if byKind[ports.UsageKindBrowser].DriftBPS != 0 || byKind[ports.UsageKindBrowser].AlertRaised {
		t.Fatalf("browser recon vector mismatch: %+v", byKind[ports.UsageKindBrowser])
	}
	if len(alerts) != 1 || alerts[0].Kind != ports.UsageKindComputer {
		t.Fatalf("expected strictly 1 alert for computer, got %+v", alerts)
	}

	// Idempotent re-run of the same window claims work once and skips alerts.
	report2, err := recon.ReconcilePreviousDay(context.Background())
	if err != nil {
		t.Fatalf("second ReconcilePreviousDay: %v", err)
	}
	if report2.AlertsRaised != 0 {
		t.Fatalf("idempotent re-run raised duplicate alerts: %+v", report2)
	}
	for _, r := range report2.Results {
		if !r.Skipped {
			t.Fatalf("expected skipped=true on duplicate recon window: %+v", r)
		}
	}

	// Verify usage.reconciled AsyncAPI events decoded cleanly.
	reconEvents := f.bus.EventsByTopic(inferbilling.TopicUsageReconciled)
	if len(reconEvents) != 3 {
		t.Fatalf("expected 3 usage.reconciled events, got %d", len(reconEvents))
	}
	for _, raw := range reconEvents {
		env, ev, err := gen.DecodeEventEnvelope(raw)
		if err != nil || env.Type != "usage.reconciled" {
			t.Fatalf("decode usage.reconciled failed: %v %+v", err, env)
		}
		if _, ok := ev.(*gen.UsageReconciledEvent); !ok {
			t.Fatalf("expected *gen.UsageReconciledEvent, got %T", ev)
		}
	}

	// Verify OTel hugo.billing.recon.drift_bps metric carries ONLY `kind` (zero entity IDs).
	var rm metricdata.ResourceMetrics
	if err := f.metricRead.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect otel metrics: %v", err)
	}
	foundDriftMetric := false
	forbiddenAttrs := map[string]bool{
		"account_id": true, "bot_id": true, "run_id": true, "user_id": true, "budget_id": true,
	}
	for _, sm := range rm.ScopeMetrics {
		for _, met := range sm.Metrics {
			if met.Name == "hugo.billing.recon.drift_bps" {
				foundDriftMetric = true
			}
			switch d := met.Data.(type) {
			case metricdata.Gauge[int64]:
				for _, dp := range d.DataPoints {
					for _, kv := range dp.Attributes.ToSlice() {
						if forbiddenAttrs[string(kv.Key)] {
							t.Fatalf("metric %s contains forbidden entity ID attribute %q", met.Name, kv.Key)
						}
					}
				}
			case metricdata.Sum[int64]:
				for _, dp := range d.DataPoints {
					for _, kv := range dp.Attributes.ToSlice() {
						if forbiddenAttrs[string(kv.Key)] {
							t.Fatalf("metric %s contains forbidden entity ID attribute %q", met.Name, kv.Key)
						}
					}
				}
			}
		}
	}
	if !foundDriftMetric {
		t.Fatalf("expected hugo.billing.recon.drift_bps OTel gauge to be recorded")
	}

	// Verify RunLoop shuts down cleanly when ctx is canceled.
	runCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := recon.RunLoop(runCtx); err != nil {
		t.Fatalf("RunLoop on canceled ctx returned error: %v", err)
	}

	// Verify WireApp registers handler on RoleAPI and reconciler on RoleScheduler.
	for _, role := range []app.Role{app.RoleAPI, app.RoleScheduler} {
		a, err := app.New(
			context.Background(),
			app.Config{
				Role:        role,
				ServiceName: "hugo-cloud-" + string(role),
			},
			app.WithAutoDeps(false),
			app.WithClock(f.clock),
			app.WithSecrets(staticSecrets{"env:BILLING_WEBHOOK_SECRET": webhookSecret}),
		)
		if err != nil {
			t.Fatalf("app.New(%s): %v", role, err)
		}
		t.Cleanup(func() { _ = a.Close(context.Background()) })
		a.Bus = f.bus
		a.Repos.Register("billing.store", f.billStore)
		a.Repos.Register("billing.meter", f.meter)
		a.Repos.Register("authz.enforcer", f.enforcer)
		inferbilling.WireApp(a)
		if _, ok := a.Repos.Lookup("billing.reconciler"); !ok {
			t.Fatalf("WireApp(%s) did not register billing.reconciler", role)
		}
		if role == app.RoleAPI && a.Server == nil {
			t.Fatalf("WireApp(api) did not wrap a.Server")
		}
	}
}

// TestBugbotR1_1_SharedMeterBudgetEventsEnvelopeAndHardStopMetric verifies R1a #1:
//   - inferbilling.WireApp creates the shared billing.meter before inferproxy.WireApp
//     so both reuse one Meter wired with AsyncAPI gen.EventEnvelope publication;
//   - Settling usage via the shared Meter publishes valid gen.EventEnvelope payloads
//     (never raw ports.BudgetEvent JSON) onto a.Bus;
//   - Both Meter and Handler record hugo.billing.budget.events with both event and
//     hard_stop metric attributes (zero entity IDs).
func TestBugbotR1_1_SharedMeterBudgetEventsEnvelopeAndHardStopMetric(t *testing.T) {
	f := newTestFixture(t, fixtureOpts{initialAcmeBal: 50_000_000})
	bus := &recordingBus{}

	memSecrets := corefakes.NewMemorySecrets()
	if err := memSecrets.Put(context.Background(), inferbilling.DefaultWebhookSecretRef, webhookSecret); err != nil {
		t.Fatalf("put webhook secret: %v", err)
	}
	if err := memSecrets.Put(context.Background(), upstream.DefaultAdminKeySecretRef, "bifrost-key-r1"); err != nil {
		t.Fatalf("put bifrost admin key: %v", err)
	}

	metricReader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(metricReader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })
	inst, err := telemetry.NewInstruments(mp.Meter("github.com/hugo-ai/hugo/internal/cloud/inference/billing"))
	if err != nil {
		t.Fatalf("new instruments: %v", err)
	}

	a, err := app.New(
		context.Background(),
		app.Config{
			Role:        app.RoleAPI,
			ServiceName: "hugo-cloud-api",
			BifrostURL:  "http://127.0.0.1:19999",
		},
		app.WithAutoDeps(false),
		app.WithClock(f.clock),
		app.WithSecrets(memSecrets),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = a.Close(context.Background()) })
	a.Bus = bus
	a.Telemetry = &telemetry.Providers{Instruments: inst}
	a.Repos.Register("billing.store", f.billStore)
	a.Repos.Register("authz.enforcer", f.enforcer)

	// Wire inferbilling BEFORE inferproxy (matching cmd/hugo-cloud/wire.go).
	inferbilling.WireApp(a)
	rawBefore, ok := a.Repos.Lookup("billing.meter")
	if !ok {
		t.Fatalf("inferbilling.WireApp did not register billing.meter")
	}
	sharedMeter, ok := rawBefore.(*meter.Meter)
	if !ok || sharedMeter == nil {
		t.Fatalf("billing.meter has unexpected type %T", rawBefore)
	}
	inferproxy.WireApp(a)
	rawAfter, _ := a.Repos.Lookup("billing.meter")
	if rawAfter != rawBefore {
		t.Fatalf("inferproxy.WireApp replaced shared billing.meter instance")
	}

	acctCtx := ports.WithAccount(context.Background(), acctAcme)
	// Configure an account budget ($1.00, 80% alert, hard_stop=true) on the shared meter.
	if _, err := sharedMeter.Budgets().PutIfVersion(acctCtx, ports.UsageBudget{
		AccountID:          acctAcme,
		MonthlyLimitMicros: 1_000_000,
		AlertThresholdPct:  80,
		HardStopEnabled:    true,
		UpdatedBy:          userAcmeOwner,
	}, 0); err != nil {
		t.Fatalf("put budget: %v", err)
	}

	// Settle a hugo_cloud call on the shared meter to trigger both threshold & exceeded.
	if _, err := sharedMeter.SettleInference(acctCtx, 0, ports.UsageRecord{
		AccountID:      acctAcme,
		BotID:          botAtlas,
		Kind:           ports.UsageKindLLM,
		CallKind:       ports.CallKindTurn,
		Provider:       "openai",
		Model:          "openai/gpt-4.1",
		HostedBy:       ports.HostedByHugoCloud,
		IdempotencyKey: "r1-shared-meter-budget-1",
		At:             f.clock.Now(),
		Outcome:        "ok",
		Tokens: ports.TokenCounts{
			InputTokens:         600_000,
			UncachedInputTokens: 600_000,
			OutputTokens:        600_000,
			TotalTokens:         1_200_000,
		},
	}); err != nil {
		t.Fatalf("SettleInference: %v", err)
	}

	// Verify both published events decode as canonical AsyncAPI gen.EventEnvelope payloads.
	threshEvents := bus.EventsByTopic("usage.budget.threshold")
	if len(threshEvents) != 1 {
		t.Fatalf("expected 1 usage.budget.threshold envelope from shared meter, got %d", len(threshEvents))
	}
	envT, typedT, err := gen.DecodeEventEnvelope(threshEvents[0])
	if err != nil {
		t.Fatalf("decode shared meter threshold envelope: %v raw=%s", err, string(threshEvents[0]))
	}
	if envT.Type != "usage.budget.threshold" || envT.AccountID != acctAcme {
		t.Fatalf("unexpected threshold envelope header: %+v", envT)
	}
	if _, ok := typedT.(*gen.UsageBudgetThresholdEvent); !ok {
		t.Fatalf("expected *gen.UsageBudgetThresholdEvent, got %T", typedT)
	}

	exEvents := bus.EventsByTopic("usage.budget.exceeded")
	if len(exEvents) != 1 {
		t.Fatalf("expected 1 usage.budget.exceeded envelope from shared meter, got %d", len(exEvents))
	}
	envE, typedE, err := gen.DecodeEventEnvelope(exEvents[0])
	if err != nil {
		t.Fatalf("decode shared meter exceeded envelope: %v raw=%s", err, string(exEvents[0]))
	}
	evE, ok := typedE.(*gen.UsageBudgetExceededEvent)
	if !ok || envE.Type != "usage.budget.exceeded" || !evE.HardStopEnabled {
		t.Fatalf("unexpected exceeded event: env=%+v typed=%+v", envE, typedE)
	}

	// Also invoke PUT /api/v1/billing/budget via the HTTP Handler to confirm Handler.emitBudgetEvent
	// records hard_stop attribute on hugo.billing.budget.events as well.
	r := chi.NewRouter()
	gen.HandlerFromMux(a.Server, r)
	owner := acmeOwner()
	putReq := httptest.NewRequest(http.MethodPut, "/api/v1/billing/budget",
		bytes.NewReader([]byte(`{"monthly_limit_micros":900000,"alert_threshold_pct":80,"hard_stop_enabled":false,"base_version":1}`)))
	putReq.Header.Set("Content-Type", "application/json")
	putReq = putReq.WithContext(enforcer.WithPrincipal(putReq.Context(), owner))
	putRec := httptest.NewRecorder()
	r.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT budget status=%d body=%s", putRec.Code, putRec.Body.String())
	}

	var rm metricdata.ResourceMetrics
	if err := metricReader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	foundHardStopTrue := false
	foundHardStopFalse := false
	for _, sm := range rm.ScopeMetrics {
		for _, mm := range sm.Metrics {
			if mm.Name != telemetry.MetricBillingBudgetEvents {
				continue
			}
			sum, ok := mm.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				evVal, hasEv := dp.Attributes.Value("event")
				hsVal, hasHS := dp.Attributes.Value("hard_stop")
				if !hasEv || !hasHS {
					t.Fatalf("hugo.billing.budget.events missing event or hard_stop attribute: %v", dp.Attributes.ToSlice())
				}
				for _, kv := range dp.Attributes.ToSlice() {
					k := string(kv.Key)
					if k == "account_id" || k == "bot_id" || k == "run_id" || k == "budget_id" {
						t.Fatalf("entity ID attribute %q leaked into hugo.billing.budget.events", k)
					}
				}
				if evVal.AsString() == "exceeded" && hsVal.AsBool() {
					foundHardStopTrue = true
				}
				if evVal.AsString() == "exceeded" && !hsVal.AsBool() {
					foundHardStopFalse = true
				}
			}
		}
	}
	if !foundHardStopTrue || !foundHardStopFalse {
		t.Fatalf("expected hard_stop=true (%v) and hard_stop=false (%v) on hugo.billing.budget.events", foundHardStopTrue, foundHardStopFalse)
	}
}

// TestBugbotR1_2_IdempotencySingleflightScopingAnd409Reuse verifies R1a #2:
//   - Concurrent duplicate requests coalesce via httpx.IdempotencyMiddleware singleflight;
//   - Payload mismatch OR (Method, Path) mismatch returns 409 with code idempotency_key_reuse;
//   - Distinct accounts (Acme vs Globex) are strictly isolated even with the same key.
func TestBugbotR1_2_IdempotencySingleflightScopingAnd409Reuse(t *testing.T) {
	var providerCalls atomic.Int32
	gate := make(chan struct{})
	started := make(chan struct{}, 1)

	fakeCheckout := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := providerCalls.Add(1)
		if n == 1 {
			select {
			case started <- struct{}{}:
			default:
			}
			<-gate
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":  fmt.Sprintf("cs_sf_%d", n),
			"url": fmt.Sprintf("https://fakes.local/checkout/cs_sf_%d", n),
		})
	}))
	defer fakeCheckout.Close()

	f := newTestFixture(t, fixtureOpts{checkoutEndpt: fakeCheckout.URL})
	acme := acmeOwner()
	globex := globexOwner()
	body := []byte(`{"amount_micros":20000000,"currency":"usd"}`)

	// 1. Launch 8 concurrent duplicate POST /api/v1/billing/checkout with same Idempotency-Key.
	const workers = 8
	results := make([]*httptest.ResponseRecorder, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(idx int) {
			defer wg.Done()
			results[idx] = f.doReq(http.MethodPost, "/api/v1/billing/checkout", body, &acme, map[string]string{
				httpx.HeaderIdempotencyKey: "r1-singleflight-key",
			})
		}(i)
	}
	<-started
	time.Sleep(25 * time.Millisecond)
	close(gate)
	wg.Wait()

	if providerCalls.Load() != 1 {
		t.Fatalf("expected singleflight to coalesce 8 concurrent duplicates to 1 provider call, got %d", providerCalls.Load())
	}
	for i, rec := range results {
		if rec.Code != http.StatusOK {
			t.Fatalf("worker %d status=%d body=%s", i, rec.Code, rec.Body.String())
		}
		if rec.Body.String() != results[0].Body.String() {
			t.Fatalf("worker %d body mismatch: got=%s want=%s", i, rec.Body.String(), results[0].Body.String())
		}
	}

	// 2. Same key + different payload -> 409 idempotency_key_reuse.
	diffPayload := f.doReq(http.MethodPost, "/api/v1/billing/checkout",
		[]byte(`{"amount_micros":99000000,"currency":"usd"}`), &acme, map[string]string{
			httpx.HeaderIdempotencyKey: "r1-singleflight-key",
		})
	if diffPayload.Code != http.StatusConflict {
		t.Fatalf("expected 409 on payload mismatch, got %d body=%s", diffPayload.Code, diffPayload.Body.String())
	}
	var prob httpx.Problem
	if err := json.Unmarshal(diffPayload.Body.Bytes(), &prob); err != nil {
		t.Fatalf("decode problem: %v", err)
	}
	if prob.Code != httpx.CodeIdempotencyKeyReuse {
		t.Fatalf("expected code=%q, got %q", httpx.CodeIdempotencyKeyReuse, prob.Code)
	}

	// 3. Same key + different (Method, Path) -> 409 idempotency_key_reuse.
	diffRoute := f.doReq(http.MethodPut, "/api/v1/billing/budget",
		[]byte(`{"monthly_limit_micros":1000000,"alert_threshold_pct":80,"base_version":0}`), &acme, map[string]string{
			httpx.HeaderIdempotencyKey: "r1-singleflight-key",
		})
	if diffRoute.Code != http.StatusConflict {
		t.Fatalf("expected 409 on cross-route reuse, got %d body=%s", diffRoute.Code, diffRoute.Body.String())
	}
	var probRoute httpx.Problem
	_ = json.Unmarshal(diffRoute.Body.Bytes(), &probRoute)
	if probRoute.Code != httpx.CodeIdempotencyKeyReuse {
		t.Fatalf("expected code=%q on cross-route reuse, got %q", httpx.CodeIdempotencyKeyReuse, probRoute.Code)
	}

	// 4. Same key on a DIFFERENT account (Globex) -> isolated, succeeds with 200 OK.
	globexRec := f.doReq(http.MethodPost, "/api/v1/billing/checkout", body, &globex, map[string]string{
		httpx.HeaderIdempotencyKey: "r1-singleflight-key",
	})
	if globexRec.Code != http.StatusOK {
		t.Fatalf("expected globex to be isolated from acme idempotency key, got %d body=%s", globexRec.Code, globexRec.Body.String())
	}
	if providerCalls.Load() != 2 {
		t.Fatalf("expected provider called twice (once per tenant), got %d", providerCalls.Load())
	}
}

// TestBugbotR1_3_CrossTenantRunAndRootRun404AndFailClosedCount verifies R1a #3:
//   - Foreign bot_id (present only in usage_ledger), foreign run_id, and foreign
//     root_run_id return 404 across usage/summary/export/budget routes;
//   - Store Count query errors fail closed (500, never 200).
func TestBugbotR1_3_CrossTenantRunAndRootRun404AndFailClosedCount(t *testing.T) {
	f := newTestFixture(t, fixtureOpts{initialAcmeBal: 10_000_000})
	acctCtx := ports.WithAccount(context.Background(), acctAcme)

	// Seed an Acme usage row with botScout (NOT in usage_budgets or bots table),
	// runOne, and rootRunOne.
	if _, err := f.meter.SettleInference(acctCtx, 0, ports.UsageRecord{
		AccountID:      acctAcme,
		BotID:          botScout,
		RunID:          runOne,
		RootRunID:      rootRunOne,
		Kind:           ports.UsageKindLLM,
		CallKind:       ports.CallKindTurn,
		Provider:       "openai",
		Model:          "openai/gpt-4.1",
		HostedBy:       ports.HostedByHugoCloud,
		IdempotencyKey: "r1-3-acme-row",
		At:             f.clock.Now(),
		Outcome:        "ok",
		Tokens:         ports.TokenCounts{InputTokens: 1000, UncachedInputTokens: 1000, OutputTokens: 500, TotalTokens: 1500},
	}); err != nil {
		t.Fatalf("seed acme usage row: %v", err)
	}

	globex := globexOwner()
	cases := []struct {
		name   string
		method string
		path   string
		body   []byte
	}{
		{"usage_foreign_ledger_bot", http.MethodGet, "/api/v1/billing/usage?bot_id=" + botScout, nil},
		{"summary_foreign_ledger_bot", http.MethodGet, "/api/v1/billing/usage/summary?bot_id=" + botScout, nil},
		{"export_foreign_ledger_bot", http.MethodGet, "/api/v1/billing/usage/export?format=json&bot_id=" + botScout, nil},
		{"budget_get_foreign_ledger_bot", http.MethodGet, "/api/v1/billing/budget?bot_id=" + botScout, nil},
		{"budget_put_foreign_ledger_bot", http.MethodPut, "/api/v1/billing/budget", []byte(`{"bot_id":"` + botScout + `","monthly_limit_micros":1000}`)},
		{"usage_foreign_run_id", http.MethodGet, "/api/v1/billing/usage?run_id=" + runOne, nil},
		{"summary_foreign_run_id", http.MethodGet, "/api/v1/billing/usage/summary?run_id=" + runOne, nil},
		{"export_foreign_run_id", http.MethodGet, "/api/v1/billing/usage/export?format=csv&run_id=" + runOne, nil},
		{"usage_foreign_root_run_id", http.MethodGet, "/api/v1/billing/usage?root_run_id=" + rootRunOne, nil},
		{"summary_foreign_root_run_id", http.MethodGet, "/api/v1/billing/usage/summary?root_run_id=" + rootRunOne, nil},
		{"export_foreign_root_run_id", http.MethodGet, "/api/v1/billing/usage/export?format=json&root_run_id=" + rootRunOne, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := f.doReq(tc.method, tc.path, tc.body, &globex, nil)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("expected 404 for %s, got %d body=%s", tc.name, rec.Code, rec.Body.String())
			}
		})
	}

	// Verify fail-closed behavior when Count query errors (drop usage_budgets table).
	if err := f.billStore.DB().Exec("DROP TABLE usage_budgets").Error; err != nil {
		t.Fatalf("drop usage_budgets: %v", err)
	}
	recErr := f.doReq(http.MethodGet, "/api/v1/billing/usage?bot_id="+botScout, nil, &globex, nil)
	if recErr.Code < 500 {
		t.Fatalf("expected 5xx fail-closed on Count error, got %d body=%s", recErr.Code, recErr.Body.String())
	}
}

// TestBugbotR1_4_ConcurrentFirstTopupWebhooksCreditBalanceUpsert verifies R1a #4:
// Concurrent distinct first-topup webhooks for an account with no existing
// credit_balances row upsert atomically via ON CONFLICT (account_id) DO NOTHING
// + re-select without unique constraint errors or lost credits.
func TestBugbotR1_4_ConcurrentFirstTopupWebhooksCreditBalanceUpsert(t *testing.T) {
	f := newTestFixture(t, fixtureOpts{initialAcmeBal: 0})
	const n = 8
	const perWebhook int64 = 1_250_000

	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			payload, _ := json.Marshal(map[string]any{
				"event_id":      fmt.Sprintf("evt_concurrent_first_%02d", idx),
				"type":          "invoice.paid",
				"account_id":    acctGlobex,
				"amount_micros": perWebhook,
				"currency":      "usd",
			})
			sig := inferbilling.SignHugoWebhook(webhookSecret, payload)
			rec := f.doReq(http.MethodPost, "/api/v1/billing/webhook", payload, nil, map[string]string{
				inferbilling.HeaderHugoSignature: sig,
			})
			if rec.Code != http.StatusOK {
				errs <- fmt.Errorf("webhook %d status=%d body=%s", idx, rec.Code, rec.Body.String())
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	globex := globexOwner()
	balRec := f.doReq(http.MethodGet, "/api/v1/billing/balance", nil, &globex, nil)
	if balRec.Code != http.StatusOK {
		t.Fatalf("GET balance status=%d body=%s", balRec.Code, balRec.Body.String())
	}
	var bal gen.Balance
	_ = json.Unmarshal(balRec.Body.Bytes(), &bal)
	wantTotal := int64(n) * perWebhook
	if bal.BalanceMicros != wantTotal {
		t.Fatalf("expected globex balance=%d after %d concurrent first-topup webhooks, got %d", wantTotal, n, bal.BalanceMicros)
	}
}

// TestBugbotR1_5_EvaluateSavedBudgetZeroMonthlyLimit verifies R1a #5:
// monthly_limit_micros == 0 matches internal/billing/meter/budget.go deterministically
// (no divide-by-zero; exceeded fires immediately; threshold fires only when spend > 0).
func TestBugbotR1_5_EvaluateSavedBudgetZeroMonthlyLimit(t *testing.T) {
	f := newTestFixture(t, fixtureOpts{initialAcmeBal: 10_000_000})
	owner := acmeOwner()

	// Case A: $0 monthly limit saved when spend == 0 -> exceeded fires (hard_stop=true),
	// no spurious threshold event.
	rec0 := f.doReq(http.MethodPut, "/api/v1/billing/budget",
		[]byte(`{"monthly_limit_micros":0,"alert_threshold_pct":80,"hard_stop_enabled":true,"base_version":0}`),
		&owner, nil)
	if rec0.Code != http.StatusOK {
		t.Fatalf("PUT $0 budget status=%d body=%s", rec0.Code, rec0.Body.String())
	}
	if got := len(f.bus.EventsByTopic("usage.budget.threshold")); got != 0 {
		t.Fatalf("expected 0 threshold events at $0 spend, got %d", got)
	}
	exA := f.bus.EventsByTopic("usage.budget.exceeded")
	if len(exA) != 1 {
		t.Fatalf("expected 1 exceeded event on $0 monthly limit at $0 spend, got %d", len(exA))
	}
	_, typedA, err := gen.DecodeEventEnvelope(exA[0])
	if err != nil {
		t.Fatalf("decode exceeded envelope: %v", err)
	}
	evA, ok := typedA.(*gen.UsageBudgetExceededEvent)
	if !ok || !evA.HardStopEnabled || evA.LimitMicros != 0 {
		t.Fatalf("unexpected exceeded event at $0 spend: %+v", typedA)
	}

	// Case B: Record positive cloud spend for botAtlas, then save a $0 bot budget ->
	// both threshold (once per period) and exceeded fire cleanly.
	acctCtx := ports.WithAccount(context.Background(), acctAcme)
	if _, err := f.meter.SettleInference(acctCtx, 0, ports.UsageRecord{
		AccountID:      acctAcme,
		BotID:          botAtlas,
		Kind:           ports.UsageKindLLM,
		CallKind:       ports.CallKindTurn,
		Provider:       "openai",
		Model:          "openai/gpt-4.1",
		HostedBy:       ports.HostedByHugoCloud,
		IdempotencyKey: "r1-5-bot-spend",
		At:             f.clock.Now(),
		Outcome:        "ok",
		Tokens:         ports.TokenCounts{InputTokens: 100_000, UncachedInputTokens: 100_000, OutputTokens: 50_000, TotalTokens: 150_000},
	}); err != nil {
		t.Fatalf("record bot spend: %v", err)
	}

	threshBefore := len(f.bus.EventsByTopic("usage.budget.threshold"))
	exBefore := len(f.bus.EventsByTopic("usage.budget.exceeded"))
	recBot := f.doReq(http.MethodPut, "/api/v1/billing/budget",
		[]byte(`{"bot_id":"`+botAtlas+`","monthly_limit_micros":0,"alert_threshold_pct":80,"hard_stop_enabled":false,"base_version":0}`),
		&owner, nil)
	if recBot.Code != http.StatusOK {
		t.Fatalf("PUT $0 bot budget status=%d body=%s", recBot.Code, recBot.Body.String())
	}
	if len(f.bus.EventsByTopic("usage.budget.threshold")) != threshBefore+1 {
		t.Fatalf("expected 1 new threshold event on $0 bot budget with spend > 0")
	}
	if len(f.bus.EventsByTopic("usage.budget.exceeded")) != exBefore+1 {
		t.Fatalf("expected 1 new exceeded event on $0 bot budget with spend > 0")
	}
}

// TestBugbotR1_6_WebhookSecretRefSchemeAndErrorHandling verifies R1b #6:
//   - DefaultWebhookSecretRef carries the canonical env: scheme required by ports.ParseSecretRef;
//   - Real corefakes.MemorySecrets validates the ref and verifies signatures cleanly;
//   - Schemeless or missing secret refs surface ErrWebhookSecretUnavailable / ports.ErrInvalidSecretRef
//     (and HTTP 503 unavailable) instead of being discarded into ErrBadSignature / 401.
func TestBugbotR1_6_WebhookSecretRefSchemeAndErrorHandling(t *testing.T) {
	if _, err := ports.ParseSecretRef(inferbilling.DefaultWebhookSecretRef); err != nil {
		t.Fatalf("DefaultWebhookSecretRef %q failed ports.ParseSecretRef: %v", inferbilling.DefaultWebhookSecretRef, err)
	}
	if inferbilling.DefaultWebhookSecretRef != "env:BILLING_WEBHOOK_SECRET" {
		t.Fatalf("DefaultWebhookSecretRef = %q, want env:BILLING_WEBHOOK_SECRET", inferbilling.DefaultWebhookSecretRef)
	}

	memSecrets := corefakes.NewMemorySecrets()
	if err := memSecrets.Put(context.Background(), inferbilling.DefaultWebhookSecretRef, webhookSecret); err != nil {
		t.Fatalf("put secret: %v", err)
	}
	payload := []byte(`{"event_id":"evt_r1_6","type":"invoice.paid","account_id":"` + acctAcme + `","amount_micros":1000000}`)
	sig := inferbilling.SignHugoWebhook(webhookSecret, payload)

	// 1. Default ref succeeds against real MemorySecrets.
	okProv := inferbilling.NewHMACBillingProvider(inferbilling.ProviderConfig{Secrets: memSecrets})
	if _, err := okProv.VerifyWebhook(context.Background(), ports.BillingWebhookRequest{
		Signature: sig,
		Body:      payload,
	}); err != nil {
		t.Fatalf("VerifyWebhook with MemorySecrets failed: %v", err)
	}

	// 2. Schemeless WebhookSecretRef with no static secret returns ErrWebhookSecretUnavailable + ErrInvalidSecretRef.
	badRefProv := inferbilling.NewHMACBillingProvider(inferbilling.ProviderConfig{
		Secrets:          memSecrets,
		WebhookSecretRef: "BILLING_WEBHOOK_SECRET",
	})
	_, err := badRefProv.VerifyWebhook(context.Background(), ports.BillingWebhookRequest{
		Signature: sig,
		Body:      payload,
	})
	if !errors.Is(err, inferbilling.ErrWebhookSecretUnavailable) || !errors.Is(err, ports.ErrInvalidSecretRef) {
		t.Fatalf("expected ErrWebhookSecretUnavailable + ErrInvalidSecretRef, got %v", err)
	}
	if errors.Is(err, ports.ErrBadSignature) {
		t.Fatalf("secret ref error must not be masqueraded as ErrBadSignature: %v", err)
	}

	// 3. HTTP handler surfaces 503 Service Unavailable (not 401/422) when webhook secret is misconfigured.
	f := newTestFixture(t, fixtureOpts{provider: badRefProv})
	rec := f.doReq(http.MethodPost, "/api/v1/billing/webhook", payload, nil, map[string]string{
		inferbilling.HeaderHugoSignature: sig,
	})
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when webhook secret is unavailable, got %d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(f.logBuf.String(), webhookSecret) {
		t.Fatalf("webhook secret leaked into logs")
	}

	// 4. Missing secret or __GENERATE placeholder fails closed with ErrWebhookSecretUnavailable.
	emptySecrets := corefakes.NewMemorySecrets()
	_ = emptySecrets.Put(context.Background(), inferbilling.DefaultWebhookSecretRef, "__GENERATE_HEX32__")
	placeholderProv := inferbilling.NewHMACBillingProvider(inferbilling.ProviderConfig{Secrets: emptySecrets})
	if _, err := placeholderProv.VerifyWebhook(context.Background(), ports.BillingWebhookRequest{
		Signature: sig,
		Body:      payload,
	}); !errors.Is(err, inferbilling.ErrWebhookSecretUnavailable) {
		t.Fatalf("expected ErrWebhookSecretUnavailable for placeholder secret, got %v", err)
	}
}

// TestBugbotR1_7_BifrostTotalsClientSecretRefAndBasicAuth verifies R1b #7:
//   - BifrostTotalsClient defaults AdminKeyRef to env:BIFROST_ADMIN_KEY (valid scheme),
//     resolves via real corefakes.MemorySecrets, and authenticates using HTTP Basic Auth
//     (admin:<key>) rather than Bearer;
//   - Invalid/schemeless ref, missing secret, or placeholder fails closed before HTTP call.
func TestBugbotR1_7_BifrostTotalsClientSecretRefAndBasicAuth(t *testing.T) {
	const adminKey = "bifrost-secret-admin-key-r1-7"
	var gotAuth atomic.Value
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		auth := r.Header.Get("Authorization")
		gotAuth.Store(auth)
		user, pass, ok := r.BasicAuth()
		if !ok || user != upstream.DefaultAdminUsername || pass != adminKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"items": []inferbilling.UpstreamUsageTotal{
				{AccountID: acctAcme, Kind: ports.UsageKindLLM, UpstreamMicros: 500_000},
			},
		})
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)

	// 1. Valid MemorySecrets with default AdminKeyRef ("env:BIFROST_ADMIN_KEY") -> HTTP Basic Auth succeeds.
	memSecrets := corefakes.NewMemorySecrets()
	if err := memSecrets.Put(context.Background(), upstream.DefaultAdminKeySecretRef, adminKey); err != nil {
		t.Fatalf("put admin key: %v", err)
	}
	client := &inferbilling.BifrostTotalsClient{
		BaseURL: srv.URL,
		Secrets: memSecrets,
	}
	items, err := client.FetchTotals(context.Background(), now.Add(-24*time.Hour), now)
	if err != nil {
		t.Fatalf("FetchTotals with valid MemorySecrets failed: %v", err)
	}
	if len(items) != 1 || items[0].UpstreamMicros != 500_000 {
		t.Fatalf("unexpected totals: %+v", items)
	}
	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte(upstream.DefaultAdminUsername+":"+adminKey))
	if got, _ := gotAuth.Load().(string); got != wantAuth {
		t.Fatalf("Authorization header = %q, want HTTP Basic Auth %q", got, wantAuth)
	}

	// 2. Schemeless AdminKeyRef fails closed with ErrInvalidSecretRef without calling upstream.
	hitsBefore := hits.Load()
	badRefClient := &inferbilling.BifrostTotalsClient{
		BaseURL:     srv.URL,
		AdminKeyRef: "BIFROST_ADMIN_KEY",
		Secrets:     memSecrets,
	}
	if _, err := badRefClient.FetchTotals(context.Background(), now.Add(-24*time.Hour), now); !errors.Is(err, ports.ErrInvalidSecretRef) {
		t.Fatalf("expected ErrInvalidSecretRef for schemeless AdminKeyRef, got %v", err)
	}
	if hits.Load() != hitsBefore {
		t.Fatalf("upstream should not be called when secret ref is invalid")
	}

	// 3. Missing secret or placeholder fails closed without calling upstream.
	emptySecrets := corefakes.NewMemorySecrets()
	missingClient := &inferbilling.BifrostTotalsClient{
		BaseURL: srv.URL,
		Secrets: emptySecrets,
	}
	if _, err := missingClient.FetchTotals(context.Background(), now.Add(-24*time.Hour), now); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing admin key, got %v", err)
	}
	_ = emptySecrets.Put(context.Background(), upstream.DefaultAdminKeySecretRef, "__GENERATE_HEX32__")
	if _, err := missingClient.FetchTotals(context.Background(), now.Add(-24*time.Hour), now); !errors.Is(err, ports.ErrUpstreamUnavailable) {
		t.Fatalf("expected ErrUpstreamUnavailable for placeholder admin key, got %v", err)
	}
	if hits.Load() != hitsBefore {
		t.Fatalf("upstream should not be called when admin key is missing or placeholder")
	}
}

// TestBugbotR2_1_WireAppUpgradesBareBillingMeterAndOpensAuditChain verifies that:
//   - Even if an earlier registrar (such as runsapi.WireApp) already registered a
//     bare billing.meter without meter.WithBudgetEvents, inferbilling.WireApp
//     upgrades billing.meter when a.Bus != nil so settling usage emits canonical
//     AsyncAPI usage.budget.threshold and usage.budget.exceeded envelopes;
//   - Calling inferbilling.WireApp a second time is idempotent and preserves the
//     already budget-event-wired Meter;
//   - Running inferbilling.WireApp before cloudaudit.WireApp lazily opens and
//     registers audit.chain from core.store.
func TestBugbotR2_1_WireAppUpgradesBareBillingMeterAndOpensAuditChain(t *testing.T) {
	f := newTestFixture(t, fixtureOpts{initialAcmeBal: 50_000_000})
	bus := &recordingBus{}

	memSecrets := corefakes.NewMemorySecrets()
	if err := memSecrets.Put(context.Background(), inferbilling.DefaultWebhookSecretRef, webhookSecret); err != nil {
		t.Fatalf("put webhook secret: %v", err)
	}
	if err := memSecrets.Put(context.Background(), upstream.DefaultAdminKeySecretRef, "bifrost-key-r2"); err != nil {
		t.Fatalf("put bifrost admin key: %v", err)
	}

	a, err := app.New(
		context.Background(),
		app.Config{
			Role:        app.RoleAPI,
			ServiceName: "hugo-cloud-api",
			BifrostURL:  "http://127.0.0.1:19999",
		},
		app.WithAutoDeps(false),
		app.WithClock(f.clock),
		app.WithSecrets(memSecrets),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = a.Close(context.Background()) })
	a.Bus = bus
	a.Repos.Register("core.store", f.coreStore)
	a.Repos.Register("billing.store", f.billStore)
	a.Repos.Register("authz.enforcer", f.enforcer)

	// Simulate an earlier registrar creating a bare Meter without WithBudgetEvents.
	bareMeter, err := meter.New(f.billStore, meter.WithClock(f.clock), meter.WithServiceName("hugo-cloud-api"))
	if err != nil {
		t.Fatalf("meter.New bare: %v", err)
	}
	a.Repos.Register("billing.meter", bareMeter)

	inferbilling.WireApp(a)
	if _, ok := a.Repos.Lookup("audit.chain"); !ok {
		t.Fatalf("inferbilling.WireApp did not lazily register audit.chain from core.store")
	}

	rawUpgraded, ok := a.Repos.Lookup("billing.meter")
	if !ok {
		t.Fatalf("billing.meter missing after inferbilling.WireApp")
	}
	upgradedMeter, ok := rawUpgraded.(*meter.Meter)
	if !ok || upgradedMeter == nil {
		t.Fatalf("billing.meter has unexpected type %T", rawUpgraded)
	}
	if upgradedMeter == bareMeter {
		t.Fatalf("inferbilling.WireApp did not upgrade bare billing.meter with budget event sink")
	}

	// Second WireApp call must preserve the already budget-event-wired Meter.
	inferbilling.WireApp(a)
	rawSecond, _ := a.Repos.Lookup("billing.meter")
	if rawSecond != rawUpgraded {
		t.Fatalf("second inferbilling.WireApp unexpectedly replaced budget-event-wired billing.meter")
	}

	acctCtx := ports.WithAccount(context.Background(), acctAcme)
	if _, err := upgradedMeter.Budgets().PutIfVersion(acctCtx, ports.UsageBudget{
		AccountID:          acctAcme,
		MonthlyLimitMicros: 1_000_000,
		AlertThresholdPct:  80,
		HardStopEnabled:    true,
		UpdatedBy:          userAcmeOwner,
	}, 0); err != nil {
		t.Fatalf("put budget: %v", err)
	}

	if _, err := upgradedMeter.SettleInference(acctCtx, 0, ports.UsageRecord{
		AccountID:      acctAcme,
		BotID:          botAtlas,
		Kind:           ports.UsageKindLLM,
		CallKind:       ports.CallKindTurn,
		Provider:       "openai",
		Model:          "openai/gpt-4.1",
		HostedBy:       ports.HostedByHugoCloud,
		IdempotencyKey: "r2-upgraded-meter-budget-1",
		At:             f.clock.Now(),
		Outcome:        "ok",
		Tokens: ports.TokenCounts{
			InputTokens:         600_000,
			UncachedInputTokens: 600_000,
			OutputTokens:        600_000,
			TotalTokens:         1_200_000,
		},
	}); err != nil {
		t.Fatalf("SettleInference: %v", err)
	}

	threshEvents := bus.EventsByTopic("usage.budget.threshold")
	if len(threshEvents) != 1 {
		t.Fatalf("expected 1 usage.budget.threshold envelope, got %d", len(threshEvents))
	}
	if _, _, err := gen.DecodeEventEnvelope(threshEvents[0]); err != nil {
		t.Fatalf("decode usage.budget.threshold envelope: %v", err)
	}
	exceedEvents := bus.EventsByTopic("usage.budget.exceeded")
	if len(exceedEvents) != 1 {
		t.Fatalf("expected 1 usage.budget.exceeded envelope, got %d", len(exceedEvents))
	}
	if _, _, err := gen.DecodeEventEnvelope(exceedEvents[0]); err != nil {
		t.Fatalf("decode usage.budget.exceeded envelope: %v", err)
	}
}

// TestBugbotR1_PutBudgetAPIKeyPrincipalFitsChar26 verifies that an API-key
// principal (`Subject: "key:<26-char-ulid>"`, `UserID: ""`) strips its subject
// kind prefix so `usage_budgets.updated_by` never exceeds PostgreSQL char(26).
func TestBugbotR1_PutBudgetAPIKeyPrincipalFitsChar26(t *testing.T) {
	f := newTestFixture(t, fixtureOpts{initialAcmeBal: 10_000_000})
	const keyULID = "01J00000000000000000KEY001"
	apiKeyPrincipal := enforcer.Principal{
		Subject:   "key:" + keyULID,
		UserID:    "",
		AccountID: acctAcme,
	}
	if _, err := f.enforcer.AddGroupingPolicy(context.Background(), apiKeyPrincipal.Subject, "role:owner", enforcer.DomainForAccount(acctAcme)); err != nil {
		t.Fatalf("grant role:owner to api key subject: %v", err)
	}

	rec := f.doReq(
		http.MethodPut,
		"/api/v1/billing/budget",
		[]byte(`{"monthly_limit_micros":25000000,"alert_threshold_pct":80,"hard_stop_enabled":false,"base_version":0}`),
		&apiKeyPrincipal,
		nil,
	)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/v1/billing/budget as API key status=%d want 200; body=%s", rec.Code, rec.Body.String())
	}

	saved, err := f.meter.Budgets().GetForScope(ports.WithAccount(context.Background(), acctAcme), "")
	if err != nil {
		t.Fatalf("GetForScope: %v", err)
	}
	if len(saved.UpdatedBy) > 26 {
		t.Fatalf("saved.UpdatedBy=%q len=%d exceeds char(26)", saved.UpdatedBy, len(saved.UpdatedBy))
	}
	if saved.UpdatedBy != keyULID {
		t.Fatalf("saved.UpdatedBy=%q, want %q", saved.UpdatedBy, keyULID)
	}
}

func TestCR042_WebhookSecretFallbackFromGSMAndSecretIDs(t *testing.T) {
	t.Setenv("BILLING_WEBHOOK_SECRET", "")

	const (
		gsmSecret = "super-secret-gsm-webhook-signing-key-cr042"
		eventBody = `{"event_id":"evt_cr042_gsm_001","type":"checkout.session.completed","account_id":"01J0000000000000000000000A","amount_micros":25000000,"currency":"usd"}`
	)

	t.Run("FallbackGSMRefVerifiesWhenEnvUnset", func(t *testing.T) {
		secrets := corefakes.NewMemorySecrets()
		_ = secrets.Put(context.Background(), inferbilling.DefaultWebhookSecretGSMRef, gsmSecret)
		p := inferbilling.NewHMACBillingProvider(inferbilling.ProviderConfig{
			Secrets:          secrets,
			WebhookSecretRef: inferbilling.DefaultWebhookSecretRef,
			FallbackSecretRefs: []string{
				inferbilling.DefaultWebhookSecretGSMRef,
				"gsm:" + inferbilling.DefaultWebhookSecretGSMID,
			},
		})

		sig := inferbilling.SignHugoWebhook(gsmSecret, []byte(eventBody))
		ev, err := p.VerifyWebhook(context.Background(), ports.BillingWebhookRequest{
			Body:      []byte(eventBody),
			Signature: sig,
		})
		if err != nil {
			t.Fatalf("VerifyWebhook via GSM fallback failed: %v", err)
		}
		if ev.EventID != "evt_cr042_gsm_001" || ev.AmountMicros != 25_000_000 {
			t.Fatalf("unexpected verified event: %+v", ev)
		}

		// Bad signature must still return ErrBadSignature (never ErrWebhookSecretUnavailable).
		_, badErr := p.VerifyWebhook(context.Background(), ports.BillingWebhookRequest{
			Body:      []byte(eventBody),
			Signature: inferbilling.SignHugoWebhook("wrong-secret", []byte(eventBody)),
		})
		if !errors.Is(badErr, ports.ErrBadSignature) {
			t.Fatalf("bad signature err = %v, want ErrBadSignature", badErr)
		}
	})

	t.Run("EnvIndirectionToGSMRefVerifies", func(t *testing.T) {
		secrets := corefakes.NewMemorySecrets()
		_ = secrets.Put(context.Background(), inferbilling.DefaultWebhookSecretRef, "gsm:"+inferbilling.DefaultWebhookSecretGSMID)
		_ = secrets.Put(context.Background(), "gsm:"+inferbilling.DefaultWebhookSecretGSMID, gsmSecret)
		p := inferbilling.NewHMACBillingProvider(inferbilling.ProviderConfig{
			Secrets:          secrets,
			WebhookSecretRef: inferbilling.DefaultWebhookSecretRef,
		})

		sig := inferbilling.SignHugoWebhook(gsmSecret, []byte(eventBody))
		ev, err := p.VerifyWebhook(context.Background(), ports.BillingWebhookRequest{
			Body:      []byte(eventBody),
			Signature: sig,
		})
		if err != nil {
			t.Fatalf("VerifyWebhook via env->gsm indirection failed: %v", err)
		}
		if ev.EventID != "evt_cr042_gsm_001" {
			t.Fatalf("unexpected event ID %q", ev.EventID)
		}
	})

	t.Run("FailedExplicitEnvGSMIndirectionFailsClosed", func(t *testing.T) {
		secrets := corefakes.NewMemorySecrets()
		_ = secrets.Put(context.Background(), inferbilling.DefaultWebhookSecretRef, "gsm:revoked-custom-webhook-secret")
		_ = secrets.Put(context.Background(), inferbilling.DefaultWebhookSecretGSMRef, gsmSecret)
		p := inferbilling.NewHMACBillingProvider(inferbilling.ProviderConfig{
			Secrets:             secrets,
			WebhookSecretRef:    inferbilling.DefaultWebhookSecretRef,
			FallbackSecretRefs:  []string{inferbilling.DefaultWebhookSecretGSMRef},
			StaticWebhookSecret: "static-should-not-bypass-explicit-gsm-ref",
		})

		_, err := p.VerifyWebhook(context.Background(), ports.BillingWebhookRequest{
			Body:      []byte(eventBody),
			Signature: inferbilling.SignHugoWebhook(gsmSecret, []byte(eventBody)),
		})
		if !errors.Is(err, inferbilling.ErrWebhookSecretUnavailable) {
			t.Fatalf("failed explicit env->gsm indirection err = %v, want ErrWebhookSecretUnavailable", err)
		}
	})

	t.Run("PlaceholderInGSMFallbackFailsClosed", func(t *testing.T) {
		secrets := corefakes.NewMemorySecrets()
		_ = secrets.Put(context.Background(), inferbilling.DefaultWebhookSecretGSMRef, "__GENERATE_HEX32__")
		p := inferbilling.NewHMACBillingProvider(inferbilling.ProviderConfig{
			Secrets:            secrets,
			WebhookSecretRef:   inferbilling.DefaultWebhookSecretRef,
			FallbackSecretRefs: []string{inferbilling.DefaultWebhookSecretGSMRef},
		})

		_, err := p.VerifyWebhook(context.Background(), ports.BillingWebhookRequest{
			Body:      []byte(eventBody),
			Signature: inferbilling.SignHugoWebhook("__GENERATE_HEX32__", []byte(eventBody)),
		})
		if !errors.Is(err, inferbilling.ErrWebhookSecretUnavailable) {
			t.Fatalf("placeholder GSM fallback err = %v, want ErrWebhookSecretUnavailable", err)
		}
	})

	t.Run("WireAppUsesSecretIDsFallbackForWebhookRoute", func(t *testing.T) {
		f := newTestFixture(t, fixtureOpts{initialAcmeBal: 1_000_000})
		secrets := corefakes.NewMemorySecrets()
		_ = secrets.Put(context.Background(), "gsm:hugo-billing-webhook-secret", gsmSecret)
		cloudApp, err := app.New(context.Background(), app.Config{
			Role:       app.RoleAPI,
			Env:        "dev",
			BaseURL:    "https://hugoai.smldev.net",
			GCPProject: "hugo-517401",
			SecretIDs: map[string]string{
				"BILLING_WEBHOOK_SECRET": "hugo-billing-webhook-secret",
			},
		},
			app.WithTelemetryOptions(
				telemetry.WithNoExport(),
				telemetry.WithLogWriter(io.Discard),
				telemetry.WithWarningWriter(io.Discard),
				telemetry.WithSetGlobal(false),
			),
			app.WithSecrets(secrets),
			app.WithRegistrations(func(a *app.App) {
				a.Repos.Register("billing.store", f.billStore)
				a.Repos.Register("billing.meter", f.meter)
			}),
			app.WithRegistrations(inferbilling.WireApp),
		)
		if err != nil {
			t.Fatalf("app.New(RoleAPI): %v", err)
		}
		defer func() { _ = cloudApp.Close(context.Background()) }()

		payload := []byte(fmt.Sprintf(
			`{"event_id":"evt_cr042_wire_001","type":"checkout.session.completed","account_id":%q,"amount_micros":25000000,"currency":"usd"}`,
			acctAcme,
		))
		req := httptest.NewRequest(http.MethodPost, "/api/v1/billing/webhook", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(inferbilling.HeaderHugoSignature, inferbilling.SignHugoWebhook(gsmSecret, payload))
		rec := httptest.NewRecorder()
		cloudApp.Router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /api/v1/billing/webhook status=%d want 200; body=%s", rec.Code, rec.Body.String())
		}
		bal, err := f.billStore.BalanceLedger().GetBalance(ports.WithAccount(context.Background(), acctAcme))
		if err != nil {
			t.Fatalf("GetBalance: %v", err)
		}
		if bal.BalanceMicros != 26_000_000 {
			t.Fatalf("BalanceMicros=%d, want 26000000", bal.BalanceMicros)
		}
	})
}

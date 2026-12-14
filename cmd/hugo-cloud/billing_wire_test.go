package main

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/billing/meter"
	runsapi "github.com/hugo-ai/hugo/internal/cloud/api/runs"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/entitlements"
	inferbilling "github.com/hugo-ai/hugo/internal/cloud/inference/billing"
	inferproxy "github.com/hugo-ai/hugo/internal/cloud/inference/proxy"
	"github.com/hugo-ai/hugo/internal/cloud/inference/upstream"
	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

// Compile-time guarantee that *entitlements.Service satisfies the proxy's CR-035 metered limit checker.
var _ inferproxy.MeteredLimitChecker = (*entitlements.Service)(nil)

type wireTestClock struct {
	now time.Time
}

func (c wireTestClock) Now() time.Time                         { return c.now }
func (c wireTestClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

type wirePublishedEvent struct {
	Topic   string
	Payload []byte
}

type wireRecordingBus struct {
	mu     sync.Mutex
	events []wirePublishedEvent
}

func (b *wireRecordingBus) Publish(_ context.Context, topic string, payload []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.events = append(b.events, wirePublishedEvent{
		Topic:   topic,
		Payload: append([]byte(nil), payload...),
	})
	return nil
}

type wireNoopSub struct{ ch chan ports.BusMessage }

func (s *wireNoopSub) Messages() <-chan ports.BusMessage { return s.ch }
func (s *wireNoopSub) Unsubscribe() error                { close(s.ch); return nil }

func (b *wireRecordingBus) Subscribe(_ context.Context, _ string) (ports.Subscription, error) {
	return &wireNoopSub{ch: make(chan ports.BusMessage)}, nil
}

func (b *wireRecordingBus) EventsByTopic(topic string) [][]byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out [][]byte
	for _, ev := range b.events {
		if ev.Topic == topic {
			out = append(out, append([]byte(nil), ev.Payload...))
		}
	}
	return out
}

func openWireTestCoreStore(t *testing.T) *corestore.Store {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "cloud_wire_billing.db")
	coreSt, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = coreSt.Close() })
	if err := coreSt.Migrate(ctx); err != nil {
		t.Fatalf("coreSt.Migrate: %v", err)
	}
	if err := storebilling.ApplySQLiteSchema(ctx, coreSt.DB()); err != nil {
		t.Fatalf("storebilling.ApplySQLiteSchema: %v", err)
	}
	if err := meter.ApplySQLiteSchema(ctx, coreSt.DB()); err != nil {
		t.Fatalf("meter.ApplySQLiteSchema: %v", err)
	}
	return coreSt
}

func assertSettlePublishesBudgetEnvelopes(
	t *testing.T,
	ctx context.Context,
	now time.Time,
	sharedMeter *meter.Meter,
	billStore *storebilling.Store,
	bus *wireRecordingBus,
	idemKey string,
) {
	t.Helper()
	const (
		acctID = "01J000000000000000000ACME1"
		botID  = "01J000000000000000000AT1S1"
		userID = "01J000000000000000000WNER1"
	)

	if err := sharedMeter.UpsertPrice(ctx, ports.PriceEntry{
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
		EffectiveFrom:          time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC),
		Enabled:                true,
	}); err != nil {
		t.Fatalf("UpsertPrice: %v", err)
	}

	acctCtx := ports.WithAccount(ctx, acctID)
	if err := billStore.BalanceLedger().Credit(acctCtx, 50_000_000); err != nil {
		t.Fatalf("Credit: %v", err)
	}
	if _, err := sharedMeter.Budgets().PutIfVersion(acctCtx, ports.UsageBudget{
		AccountID:          acctID,
		MonthlyLimitMicros: 1_000_000,
		AlertThresholdPct:  80,
		HardStopEnabled:    true,
		UpdatedBy:          userID,
	}, 0); err != nil {
		t.Fatalf("PutIfVersion: %v", err)
	}

	// Settle a hugo_cloud LLM call whose cost ($6.00) crosses both the 80%
	// threshold and 100% monthly limit ($1.00).
	if _, err := sharedMeter.SettleInference(acctCtx, 0, ports.UsageRecord{
		AccountID:      acctID,
		BotID:          botID,
		Kind:           ports.UsageKindLLM,
		CallKind:       ports.CallKindTurn,
		Provider:       "openai",
		Model:          "openai/gpt-4.1",
		HostedBy:       ports.HostedByHugoCloud,
		IdempotencyKey: idemKey,
		At:             now,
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
		t.Fatalf("expected 1 usage.budget.threshold envelope on a.Bus, got %d", len(threshEvents))
	}
	envT, typedT, err := gen.DecodeEventEnvelope(threshEvents[0])
	if err != nil {
		t.Fatalf("decode usage.budget.threshold envelope: %v raw=%s", err, string(threshEvents[0]))
	}
	if envT.Type != "usage.budget.threshold" || envT.AccountID != acctID {
		t.Fatalf("unexpected threshold envelope header: type=%s account=%s", envT.Type, envT.AccountID)
	}
	payloadT, ok := typedT.(*gen.UsageBudgetThresholdEvent)
	if !ok {
		t.Fatalf("expected *gen.UsageBudgetThresholdEvent, got %T", typedT)
	}
	if payloadT.LimitMicros != 1_000_000 || payloadT.SpendMicros <= payloadT.LimitMicros || payloadT.ThresholdPct != 80 {
		t.Fatalf("unexpected threshold payload: %+v", payloadT)
	}

	exceedEvents := bus.EventsByTopic("usage.budget.exceeded")
	if len(exceedEvents) != 1 {
		t.Fatalf("expected 1 usage.budget.exceeded envelope on a.Bus, got %d", len(exceedEvents))
	}
	envE, typedE, err := gen.DecodeEventEnvelope(exceedEvents[0])
	if err != nil {
		t.Fatalf("decode usage.budget.exceeded envelope: %v raw=%s", err, string(exceedEvents[0]))
	}
	if envE.Type != "usage.budget.exceeded" || envE.AccountID != acctID {
		t.Fatalf("unexpected exceeded envelope header: type=%s account=%s", envE.Type, envE.AccountID)
	}
	payloadE, ok := typedE.(*gen.UsageBudgetExceededEvent)
	if !ok {
		t.Fatalf("expected *gen.UsageBudgetExceededEvent, got %T", typedE)
	}
	if payloadE.LimitMicros != 1_000_000 || payloadE.SpendMicros <= payloadE.LimitMicros || !payloadE.HardStopEnabled {
		t.Fatalf("unexpected exceeded payload: %+v", payloadE)
	}
}

// TestCloudWireSharedBillingMeterPublishesBudgetEvents verifies that running
// the full cmd/hugo-cloud Wire registrar list (including corestore,
// inferbilling, runsapi, cloudaudit, and inferproxy) with "core.store"
// populated produces a shared "billing.meter" that publishes canonical AsyncAPI
// usage.budget.threshold and usage.budget.exceeded envelopes onto a.Bus, and
// that even out-of-order wiring (runsapi before inferbilling) cannot drop the
// budget event sink.
func TestCloudWireSharedBillingMeterPublishesBudgetEvents(t *testing.T) {
	now := time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC)
	clk := wireTestClock{now: now}

	t.Run("full_cmd_hugo_cloud_registrations_order", func(t *testing.T) {
		ctx := context.Background()
		coreSt := openWireTestCoreStore(t)
		bus := &wireRecordingBus{}
		memSecrets := corefakes.NewMemorySecrets()
		_ = memSecrets.Put(ctx, inferbilling.DefaultWebhookSecretRef, "whsec_wire_test_secret_0123456789")
		_ = memSecrets.Put(ctx, upstream.DefaultAdminKeySecretRef, "bifrost-wire-test-key")

		seedDeps := func(a *app.App) {
			a.Bus = bus
			a.Repos.Register("core.store", coreSt)
		}
		allRegs := make([]app.Registration, 0, 1+len(registrations))
		allRegs = append(allRegs, seedDeps)
		allRegs = append(allRegs, registrations...)

		a, err := app.New(
			ctx,
			app.Config{
				Role:        app.RoleAPI,
				ServiceName: "hugo-cloud-api",
				BifrostURL:  "http://127.0.0.1:19999",
			},
			app.WithAutoDeps(false),
			app.WithTelemetry(testTelemetryProviders(t, "hugo-cloud-api", nil)),
			app.WithClock(clk),
			app.WithSecrets(memSecrets),
			app.WithRegistrations(allRegs...),
		)
		if err != nil {
			t.Fatalf("app.New with full registrations: %v", err)
		}
		t.Cleanup(func() { _ = a.Close(context.Background()) })

		rawMeter, ok := a.Repos.Lookup("billing.meter")
		if !ok {
			t.Fatalf("full cmd/hugo-cloud wiring did not register billing.meter")
		}
		sharedMeter, ok := rawMeter.(*meter.Meter)
		if !ok || sharedMeter == nil {
			t.Fatalf("billing.meter has unexpected type %T", rawMeter)
		}
		rawStore, ok := a.Repos.Lookup("billing.store")
		if !ok {
			t.Fatalf("full cmd/hugo-cloud wiring did not register billing.store")
		}
		billStore, ok := rawStore.(*storebilling.Store)
		if !ok || billStore == nil {
			t.Fatalf("billing.store has unexpected type %T", rawStore)
		}
		if _, ok := a.Repos.Lookup("billing.reconciler"); !ok {
			t.Fatalf("full cmd/hugo-cloud wiring did not register billing.reconciler")
		}
		if _, ok := a.Repos.Lookup("bots.runs"); !ok {
			t.Fatalf("full cmd/hugo-cloud wiring did not run runsapi.WireApp against core.store")
		}
		if _, ok := a.Repos.Lookup("audit.chain"); !ok {
			t.Fatalf("full cmd/hugo-cloud wiring did not register audit.chain")
		}
		if a.Server == nil {
			t.Fatalf("full cmd/hugo-cloud wiring did not wrap a.Server")
		}

		assertSettlePublishesBudgetEnvelopes(t, ctx, now, sharedMeter, billStore, bus, "wire-full-reg-settle-1")
	})

	t.Run("out_of_order_runsapi_before_inferbilling_upgrades_meter", func(t *testing.T) {
		ctx := context.Background()
		coreSt := openWireTestCoreStore(t)
		bus := &wireRecordingBus{}
		memSecrets := corefakes.NewMemorySecrets()
		_ = memSecrets.Put(ctx, inferbilling.DefaultWebhookSecretRef, "whsec_wire_test_secret_0123456789")
		_ = memSecrets.Put(ctx, upstream.DefaultAdminKeySecretRef, "bifrost-wire-test-key")

		a, err := app.New(
			ctx,
			app.Config{
				Role:        app.RoleAPI,
				ServiceName: "hugo-cloud-api",
				BifrostURL:  "http://127.0.0.1:19999",
			},
			app.WithAutoDeps(false),
			app.WithTelemetry(testTelemetryProviders(t, "hugo-cloud-api", nil)),
			app.WithClock(clk),
			app.WithSecrets(memSecrets),
		)
		if err != nil {
			t.Fatalf("app.New: %v", err)
		}
		t.Cleanup(func() { _ = a.Close(context.Background()) })
		a.Bus = bus
		a.Repos.Register("core.store", coreSt)

		// Deliberately run runsapi.WireApp first so it registers a bare
		// billing.meter without meter.WithBudgetEvents.
		runsapi.WireApp(a)
		bareRaw, ok := a.Repos.Lookup("billing.meter")
		if !ok {
			t.Fatalf("runsapi.WireApp did not register bare billing.meter")
		}
		bareMeter, ok := bareRaw.(*meter.Meter)
		if !ok || bareMeter == nil {
			t.Fatalf("bare billing.meter has unexpected type %T", bareRaw)
		}

		// inferbilling.WireApp must detect the bare meter and replace it with
		// a budget-event-wired Meter sharing the same billing.store.
		inferbilling.WireApp(a)
		upgradedRaw, ok := a.Repos.Lookup("billing.meter")
		if !ok {
			t.Fatalf("inferbilling.WireApp lost billing.meter registration")
		}
		upgradedMeter, ok := upgradedRaw.(*meter.Meter)
		if !ok || upgradedMeter == nil {
			t.Fatalf("upgraded billing.meter has unexpected type %T", upgradedRaw)
		}
		if upgradedMeter == bareMeter {
			t.Fatalf("inferbilling.WireApp kept bare billing.meter without budget event sink")
		}

		// Subsequent inferproxy.WireApp must reuse the upgraded shared meter.
		inferproxy.WireApp(a)
		afterProxyRaw, _ := a.Repos.Lookup("billing.meter")
		if afterProxyRaw != upgradedRaw {
			t.Fatalf("inferproxy.WireApp replaced upgraded billing.meter")
		}

		billStoreRaw, _ := a.Repos.Lookup("billing.store")
		billStore, ok := billStoreRaw.(*storebilling.Store)
		if !ok || billStore == nil {
			t.Fatalf("billing.store missing after wiring")
		}

		assertSettlePublishesBudgetEnvelopes(t, ctx, now, upgradedMeter, billStore, bus, "wire-out-of-order-settle-1")
	})
}

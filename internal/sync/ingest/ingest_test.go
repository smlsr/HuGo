package ingest_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.37.0"
	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	authdevices "github.com/hugo-ai/hugo/internal/auth/devices"
	"github.com/hugo-ai/hugo/internal/billing/meter"
	meterfake "github.com/hugo-ai/hugo/internal/billing/meter/fake"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/store/routines"
	syncingest "github.com/hugo-ai/hugo/internal/sync/ingest"
	"github.com/hugo-ai/hugo/internal/telemetry"
	tunnelhub "github.com/hugo-ai/hugo/internal/tunnel/hub"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	testAcctAcme  = "01J0000000000000000000ACME"
	testAcctBeta  = "01J0000000000000000000BETA"
	testDev1      = "01J0000000000000000000DEV1"
	testDevRev    = "01J0000000000000000000DEVR"
	testBotAtlas  = "01J000000000000000000ATLAS"
	testConv1     = "01J000000000000000000CONV1"
	testRun1      = "01J0000000000000000000RUN1"
	testRun2      = "01J0000000000000000000RUN2"
	testRunStale  = "01J00000000000000000RUNSTL"
	testMsg1      = "01J0000000000000000000MSG1"
	testMsg2      = "01J0000000000000000000MSG2"
	testTool1     = "01J000000000000000000TOOL1"
	testAppr1     = "01J000000000000000000APPR1"
	testRoutine1  = "01J000000000000000000RTN01"
	testTrigger1  = "01J000000000000000000TRG01"
	testUserOwner = "01J000000000000000000OWNER"
	testCompFly   = "01J000000000000000000CFLY1"
	testCompE2B   = "01J000000000000000000CE2B1"
	testCompDock  = "01J000000000000000000CDCK1"
)

type testClock struct {
	mu sync.RWMutex
	t  time.Time
}

func newTestClock(t time.Time) *testClock {
	return &testClock{t: t.UTC()}
}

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

func (c *testClock) Advance(d time.Duration) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
	return c.t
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

type testHarness struct {
	coreStore      *corestore.Store
	db             *gorm.DB
	billingStore   *storebilling.Store
	usageMeter     *meter.Meter
	approvalsStore *approvals.Store
	bus            *fakes.MemoryBus
	clock          *testClock
	ing            *syncingest.Ingestor
	logBuf         *syncBuffer
	metricReader   *sdkmetric.ManualReader
	meterProvider  *sdkmetric.MeterProvider
	traceProvider  *sdktrace.TracerProvider
}

func newTestHarness(t *testing.T, withPrices bool) *testHarness {
	t.Helper()
	ctx := context.Background()
	clk := newTestClock(time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC))

	dbPath := filepath.Join(t.TempDir(), "sync-ingest-test.db")
	cs, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("corestore.Open(sqlite): %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })

	sqlDB, err := cs.DB().DB()
	if err != nil {
		t.Fatalf("cs.DB().DB(): %v", err)
	}

	if err := cs.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate(sqlite): %v", err)
	}
	runner, err := migrate.New(migrate.DialectSQLite, sqlDB)
	if err != nil {
		t.Fatalf("migrate.New(sqlite): %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		t.Fatalf("migrate.Up(sqlite): %v", err)
	}
	if err := devices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("devices.MigrateSQLiteCloudTables: %v", err)
	}

	bStore, err := storebilling.New(storebilling.DialectSQLite, cs.DB(), storebilling.WithClock(clk))
	if err != nil {
		t.Fatalf("storebilling.New: %v", err)
	}
	if err := bStore.MigrateSQLite(ctx); err != nil {
		t.Fatalf("bStore.MigrateSQLite: %v", err)
	}
	if err := meter.ApplySQLiteSchema(ctx, cs.DB()); err != nil {
		t.Fatalf("meter.ApplySQLiteSchema: %v", err)
	}

	bus := fakes.NewMemoryBus(clk)

	res, err := resource.New(ctx,
		resource.WithAttributes(
			semconv.ServiceName("hugo-cloud-hub"),
			semconv.ServiceVersion(buildinfo.FullVersion()),
		),
	)
	if err != nil {
		t.Fatalf("resource.New: %v", err)
	}
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithResource(res), sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })

	tp := sdktrace.NewTracerProvider(sdktrace.WithResource(res))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	inst, err := telemetry.NewInstruments(mp.Meter(telemetry.InstrumentationName))
	if err != nil {
		t.Fatalf("telemetry.NewInstruments: %v", err)
	}

	logBuf := &syncBuffer{}
	logger := telemetry.NewLogger(
		"hugo-cloud-hub",
		telemetry.WithLogOutput(logBuf),
		telemetry.WithDisableOTelLogBridge(),
	)

	um, err := meter.New(bStore,
		meter.WithClock(clk),
		meter.WithLogger(logger),
		meter.WithInstruments(inst),
		meter.WithServiceName("hugo-cloud-hub"),
		meter.WithBudgetEvents(nil, bus),
	)
	if err != nil {
		t.Fatalf("meter.New: %v", err)
	}

	if withPrices {
		pricePath := filepath.Join("..", "..", "..", "fixtures", "data", "billing", "price_list.json")
		prices, err := meterfake.LoadPriceListFile(pricePath)
		if err != nil {
			t.Fatalf("LoadPriceListFile: %v", err)
		}
		for _, p := range prices {
			if err := um.UpsertPrice(ctx, p); err != nil {
				t.Fatalf("UpsertPrice(%s): %v", p.Model, err)
			}
		}
	}

	apprStore, err := approvals.OpenGORM(cs.DB(), approvals.WithClock(clk))
	if err != nil {
		t.Fatalf("approvals.OpenGORM: %v", err)
	}

	seedBaseFixtures(t, cs.DB(), clk.Now())

	ing, err := syncingest.New(syncingest.Config{
		DB:                cs.DB(),
		Bus:               bus,
		UsageMeter:        um,
		Clock:             clk,
		Logger:            logger,
		TracerProvider:    tp,
		SyncEventsCounter: inst.SyncEvents,
		ComputeHeartbeat:  60 * time.Second,
	})
	if err != nil {
		t.Fatalf("syncingest.New: %v", err)
	}

	return &testHarness{
		coreStore:      cs,
		db:             cs.DB(),
		billingStore:   bStore,
		usageMeter:     um,
		approvalsStore: apprStore,
		bus:            bus,
		clock:          clk,
		ing:            ing,
		logBuf:         logBuf,
		metricReader:   reader,
		meterProvider:  mp,
		traceProvider:  tp,
	}
}

func seedBaseFixtures(t *testing.T, db *gorm.DB, now time.Time) {
	t.Helper()
	// Accounts
	for _, acct := range []corestore.Account{
		{ID: testAcctAcme, Slug: "acme", Name: "Acme Corp", PlanID: "pro", CreatedAt: now},
		{ID: testAcctBeta, Slug: "beta", Name: "Beta Corp", PlanID: "pro", CreatedAt: now},
	} {
		if err := db.Create(&acct).Error; err != nil {
			t.Fatalf("seed account %s: %v", acct.ID, err)
		}
	}

	// Active device + revoked device for Acme.
	revokedAt := now.Add(-time.Hour)
	for _, dev := range []devices.Device{
		{
			ID:        testDev1,
			AccountID: testAcctAcme,
			Name:      "atlas-macbook",
			Kind:      devices.DeviceKindDesktop,
			PublicKey: []byte("0123456789abcdef0123456789abcdef"),
			CreatedAt: now,
		},
		{
			ID:        testDevRev,
			AccountID: testAcctAcme,
			Name:      "revoked-macbook",
			Kind:      devices.DeviceKindDesktop,
			PublicKey: []byte("fedcba9876543210fedcba9876543210"),
			RevokedAt: &revokedAt,
			CreatedAt: now,
		},
	} {
		if err := db.Create(&dev).Error; err != nil {
			t.Fatalf("seed device %s: %v", dev.ID, err)
		}
	}

	// Bot atlas + conversation.
	if err := db.Exec(
		`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at)
		 VALUES (?, ?, 'atlas', 'be helpful', '{}', 'desktop', 'balanced', 1, 1, ?)`,
		testBotAtlas, testAcctAcme, now,
	).Error; err != nil {
		t.Fatalf("seed bot: %v", err)
	}

	if err := db.Exec(
		`INSERT INTO conversations (id, account_id, bot_id, kind, title, created_at)
		 VALUES (?, ?, ?, 'dm', 'General', ?)`,
		testConv1, testAcctAcme, testBotAtlas, now,
	).Error; err != nil {
		t.Fatalf("seed conversation: %v", err)
	}

	// Routine + trigger.
	if err := db.Exec(
		`INSERT INTO routines (id, account_id, bot_id, name, instruction, enabled, remember_items, retry, version)
		 VALUES (?, ?, ?, 'morning-brief', 'summarize inbox', 1, 1, 'none', 1)`,
		testRoutine1, testAcctAcme, testBotAtlas,
	).Error; err != nil {
		t.Fatalf("seed routine: %v", err)
	}
	if err := db.Exec(
		`INSERT INTO routine_triggers (id, account_id, routine_id, kind, spec)
		 VALUES (?, ?, ?, 'cron', '{"expr":"0 9 * * *"}')`,
		testTrigger1, testAcctAcme, testRoutine1,
	).Error; err != nil {
		t.Fatalf("seed routine_trigger: %v", err)
	}

	// Seed credit_balances for Acme so CR-012 zero-debit assertions can verify exact balance preservation.
	if err := db.Exec(
		`INSERT INTO credit_balances (account_id, balance_micros, reserved_micros, updated_at)
		 VALUES (?, ?, 0, ?)`,
		testAcctAcme, int64(5_000_000), now,
	).Error; err != nil {
		t.Fatalf("seed credit_balance: %v", err)
	}
}

func mustMarshal(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return b
}

func drainSub(sub ports.Subscription) []ports.BusMessage {
	var out []ports.BusMessage
	for {
		select {
		case m := <-sub.Messages():
			out = append(out, m)
		default:
			return out
		}
	}
}

// TestAC1_DuplicateBatchIdempotentAndSameAck verifies AC-1:
// Given the same batch twice, when ingested, then rows are written once and
// the ack is the same (both via direct API and yamux sync stream).
func TestAC1_DuplicateBatchIdempotentAndSameAck(t *testing.T) {
	h := newTestHarness(t, false)
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	now := h.clock.Now()

	acctSub, err := h.bus.Subscribe(ctx, syncingest.AccountEventsTopic(testAcctAcme))
	if err != nil {
		t.Fatalf("bus.Subscribe: %v", err)
	}
	defer func() { _ = acctSub.Unsubscribe() }()

	dur := int64(42)
	batch := []gen.EventEnvelope{
		{
			Type:           string(gen.EventTypeRunStarted),
			AccountID:      testAcctAcme,
			DeviceID:       testDev1,
			Seq:            1,
			Fence:          1,
			At:             now,
			BotID:          testBotAtlas,
			ConversationID: testConv1,
			RunID:          testRun1,
			Data: mustMarshal(t, gen.RunStartedEvent{
				RunID:     testRun1,
				Status:    "running",
				Origin:    "chat",
				StartedAt: now.Format(time.RFC3339Nano),
			}),
		},
		{
			Type:           string(gen.EventTypeToolStarted),
			AccountID:      testAcctAcme,
			DeviceID:       testDev1,
			Seq:            2,
			Fence:          1,
			At:             now.Add(time.Second),
			BotID:          testBotAtlas,
			ConversationID: testConv1,
			RunID:          testRun1,
			Data: mustMarshal(t, map[string]any{
				"call_id":  testTool1,
				"tool":     "fs.read",
				"kind":     "read",
				"summary":  "read readme",
				"decision": "allow",
				"args":     map[string]any{"path": "README.md"},
			}),
		},
		{
			Type:           string(gen.EventTypeToolFinished),
			AccountID:      testAcctAcme,
			DeviceID:       testDev1,
			Seq:            3,
			Fence:          1,
			At:             now.Add(2 * time.Second),
			BotID:          testBotAtlas,
			ConversationID: testConv1,
			RunID:          testRun1,
			Data: mustMarshal(t, gen.ToolFinishedEvent{
				CallID:     testTool1,
				Tool:       "fs.read",
				Kind:       "read",
				Summary:    "read readme",
				Decision:   "allow",
				Outcome:    "ok",
				DurationMs: &dur,
				ResultRef:  "blob:sha256:abc",
			}),
		},
		{
			Type:           string(gen.EventTypeMessageCreated),
			AccountID:      testAcctAcme,
			DeviceID:       testDev1,
			Seq:            4,
			Fence:          1,
			At:             now.Add(3 * time.Second),
			BotID:          testBotAtlas,
			ConversationID: testConv1,
			RunID:          testRun1,
			Data: mustMarshal(t, gen.MessageCreatedEvent{
				ID:             testMsg1,
				Role:           "assistant",
				ConversationID: testConv1,
				RunID:          testRun1,
				Blocks:         []gen.EventMessageBlock{{Kind: "text", Text: "Done reading."}},
				CreatedAt:      now.Add(3 * time.Second).Format(time.RFC3339Nano),
			}),
		},
	}

	res1, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{DeviceID: testDev1, Events: batch})
	if err != nil {
		t.Fatalf("first IngestBatch: %v", err)
	}
	if res1.Accepted != 4 || res1.Duplicates != 0 || res1.AckSeq != 4 {
		t.Fatalf("first batch result = %+v, want accepted=4 duplicates=0 ack_seq=4", res1)
	}
	firstBusMsgs := drainSub(acctSub)
	if len(firstBusMsgs) != 4 {
		t.Fatalf("bus published %d events on first batch, want 4", len(firstBusMsgs))
	}

	// Second ingest of the identical batch must write zero new rows, publish zero
	// duplicate bus events, and return the exact same ack_seq=4.
	res2, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{DeviceID: testDev1, Events: batch})
	if err != nil {
		t.Fatalf("second IngestBatch: %v", err)
	}
	if res2.Accepted != 0 || res2.Duplicates != 4 || res2.AckSeq != res1.AckSeq {
		t.Fatalf("second batch result = %+v, want accepted=0 duplicates=4 ack_seq=%d", res2, res1.AckSeq)
	}
	secondBusMsgs := drainSub(acctSub)
	if len(secondBusMsgs) != 0 {
		t.Fatalf("bus published %d duplicate events on replay, want 0", len(secondBusMsgs))
	}

	// Verify exact row counts across device_events and projected tables.
	assertCount := func(table string, want int64) {
		t.Helper()
		var cnt int64
		if err := h.db.Table(table).Where("account_id = ?", testAcctAcme).Count(&cnt).Error; err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		if cnt != want {
			t.Fatalf("%s count = %d, want %d", table, cnt, want)
		}
	}
	assertCount("device_events", 4)
	assertCount("runs", 1)
	assertCount("tool_calls", 1)
	assertCount("messages", 1)

	// Replay the same batch over ServeStream and verify identical ack frame.
	clientConn, serverConn := net.Pipe()
	errCh := make(chan error, 1)
	go func() {
		errCh <- h.ing.ServeStream(context.Background(), testAcctAcme, testDev1, serverConn)
	}()

	frameBytes, err := json.Marshal(syncingest.SyncFrame{Type: syncingest.FrameTypeEvents, Events: batch})
	if err != nil {
		t.Fatalf("marshal sync frame: %v", err)
	}
	if _, err := clientConn.Write(append(frameBytes, '\n')); err != nil {
		t.Fatalf("write sync frame: %v", err)
	}
	ackLine, err := bufio.NewReader(clientConn).ReadBytes('\n')
	if err != nil {
		t.Fatalf("read ack frame: %v", err)
	}
	var ack syncingest.AckFrame
	if err := json.Unmarshal(ackLine, &ack); err != nil {
		t.Fatalf("unmarshal ack frame: %v", err)
	}
	if ack.Type != syncingest.FrameTypeAck || ack.AckSeq != 4 || ack.Accepted != 0 || ack.Duplicates != 4 {
		t.Fatalf("stream replay ack = %+v, want type=ack ack_seq=4 accepted=0 duplicates=4", ack)
	}
	_ = clientConn.Close()
	if err := <-errCh; err != nil {
		t.Fatalf("ServeStream exit error: %v", err)
	}
}

// TestAC2_StaleFenceRejectedAndRunMarkedInterrupted verifies AC-2:
// Given an event with fence 3 while the lease fence is 4, when ingested, then
// it is rejected and the run is marked interrupted.
func TestAC2_StaleFenceRejectedAndRunMarkedInterrupted(t *testing.T) {
	h := newTestHarness(t, false)
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	now := h.clock.Now()

	// Seed an active run originally started under fence 3.
	if err := h.db.Create(&bots.Run{
		ID:             testRunStale,
		AccountID:      testAcctAcme,
		BotID:          testBotAtlas,
		ConversationID: testConv1,
		Origin:         "chat",
		Status:         "running",
		Fence:          3,
		StartedAt:      now.Add(-time.Minute),
	}).Error; err != nil {
		t.Fatalf("seed active run: %v", err)
	}

	// Active lease has advanced to fence 4 (failover occurred).
	if err := h.db.Create(&devices.BotLease{
		BotID:     testBotAtlas,
		AccountID: testAcctAcme,
		DeviceID:  testDev1,
		Fence:     4,
		ExpiresAt: now.Add(time.Minute),
	}).Error; err != nil {
		t.Fatalf("seed bot_lease fence=4: %v", err)
	}

	intSub, err := h.bus.Subscribe(ctx, string(gen.EventTypeRunInterrupted))
	if err != nil {
		t.Fatalf("bus.Subscribe(run.interrupted): %v", err)
	}
	defer func() { _ = intSub.Unsubscribe() }()

	// Submit an event from the stale lease holder carrying fence 3.
	staleBatch := []gen.EventEnvelope{
		{
			Type:           string(gen.EventTypeMessageCreated),
			AccountID:      testAcctAcme,
			DeviceID:       testDev1,
			Seq:            1,
			Fence:          3,
			At:             now,
			BotID:          testBotAtlas,
			ConversationID: testConv1,
			RunID:          testRunStale,
			Data: mustMarshal(t, gen.MessageCreatedEvent{
				ID:             testMsg2,
				Role:           "assistant",
				ConversationID: testConv1,
				RunID:          testRunStale,
				Blocks:         []gen.EventMessageBlock{{Kind: "text", Text: "stale output"}},
			}),
		},
	}

	res, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{DeviceID: testDev1, Events: staleBatch})
	if err != nil {
		t.Fatalf("IngestBatch stale fence: %v", err)
	}
	if res.Accepted != 0 || len(res.Rejected) != 1 || res.AckSeq != 1 {
		t.Fatalf("stale batch result = %+v, want accepted=0 rejected=1 ack_seq=1", res)
	}
	rej := res.Rejected[0]
	if rej.Reason != syncingest.ReasonStaleFence || rej.PresentedFence != 3 || rej.CurrentFence != 4 || rej.RunID != testRunStale {
		t.Fatalf("rejected detail = %+v, want reason=stale_fence presented=3 current=4 run=%s", rej, testRunStale)
	}

	// Stale event must NOT be projected into messages or stored with stale content;
	// only a lightweight sync.rejected.stale_fence tombstone row is recorded so
	// contiguous AckSeq advances past seq=1.
	var nonTombstoneCnt, tombstoneCnt, msgCnt int64
	_ = h.db.Table("device_events").Where("account_id = ? AND type <> ?", testAcctAcme, syncingest.EventTypeRejectedStaleFence).Count(&nonTombstoneCnt).Error
	_ = h.db.Table("device_events").Where("account_id = ? AND type = ?", testAcctAcme, syncingest.EventTypeRejectedStaleFence).Count(&tombstoneCnt).Error
	_ = h.db.Table("messages").Where("account_id = ?", testAcctAcme).Count(&msgCnt).Error
	if nonTombstoneCnt != 0 || tombstoneCnt != 1 || msgCnt != 0 {
		t.Fatalf("stale event polluted tables: non_tombstone=%d tombstone=%d messages=%d", nonTombstoneCnt, tombstoneCnt, msgCnt)
	}

	// Run must now be marked "interrupted" with ended_at populated.
	var run bots.Run
	if err := h.db.Where("id = ? AND account_id = ?", testRunStale, testAcctAcme).Take(&run).Error; err != nil {
		t.Fatalf("load run %s: %v", testRunStale, err)
	}
	if run.Status != "interrupted" || run.EndedAt == nil {
		t.Fatalf("run after stale fence = {status:%q ended_at:%v}, want status=interrupted ended_at!=nil", run.Status, run.EndedAt)
	}

	// Cloud must publish a run.interrupted event on the bus with expected_fence=4.
	msgs := drainSub(intSub)
	if len(msgs) != 1 {
		t.Fatalf("run.interrupted bus messages = %d, want 1", len(msgs))
	}
	env, ev, err := gen.DecodeEventEnvelope(msgs[0].Payload)
	if err != nil {
		t.Fatalf("DecodeEventEnvelope(run.interrupted): %v", err)
	}
	intEv, ok := ev.(*gen.RunInterruptedEvent)
	if !ok {
		t.Fatalf("decoded event type = %T, want *gen.RunInterruptedEvent", ev)
	}
	if env.RunID != testRunStale || intEv.RunID != testRunStale || intEv.Status != "interrupted" ||
		intEv.ExpectedFence == nil || *intEv.ExpectedFence != 4 || intEv.Reason != syncingest.ReasonStaleFence {
		t.Fatalf("run.interrupted payload mismatch: env=%+v ev=%+v", env, intEv)
	}

	// Replaying seq=1 is idempotently deduplicated with zero duplicate run.interrupted events.
	replayRes, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{DeviceID: testDev1, Events: staleBatch})
	if err != nil {
		t.Fatalf("IngestBatch stale replay: %v", err)
	}
	if replayRes.Accepted != 0 || replayRes.Duplicates != 1 || len(replayRes.Rejected) != 0 || replayRes.AckSeq != 1 {
		t.Fatalf("stale replay result = %+v, want accepted=0 duplicates=1 rejected=0 ack_seq=1", replayRes)
	}
	if extra := drainSub(intSub); len(extra) != 0 {
		t.Fatalf("stale replay emitted %d extra run.interrupted events, want 0", len(extra))
	}

	// Subsequent event on seq=2 with current fence 4 must succeed and advance AckSeq to 2.
	validRes, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
		DeviceID: testDev1,
		Events: []gen.EventEnvelope{
			{
				Type:           string(gen.EventTypeRunStarted),
				AccountID:      testAcctAcme,
				DeviceID:       testDev1,
				Seq:            2,
				Fence:          4,
				At:             now.Add(time.Second),
				BotID:          testBotAtlas,
				ConversationID: testConv1,
				RunID:          testRun2,
				Data: mustMarshal(t, gen.RunStartedEvent{
					RunID:  testRun2,
					Status: "running",
					Origin: "chat",
				}),
			},
		},
	})
	if err != nil {
		t.Fatalf("IngestBatch fence=4: %v", err)
	}
	if validRes.Accepted != 1 || len(validRes.Rejected) != 0 || validRes.AckSeq != 2 {
		t.Fatalf("fence=4 result = %+v, want accepted=1 rejected=0 ack_seq=2", validRes)
	}
}

// TestAC3_ObservabilitySyncEventsMetricVersionAndStructuredLog verifies AC-3:
// After one pass of the sync ingest flow, hugo.sync.events is emitted with
// service.version equal to buildinfo.FullVersion() (matching `make version`),
// zero entity IDs in metric attributes, and structured tun.sync_ingest logs
// free of sensitive message text.
func TestAC3_ObservabilitySyncEventsMetricVersionAndStructuredLog(t *testing.T) {
	h := newTestHarness(t, false)
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	now := h.clock.Now()

	const secretMarker = "SUPER_SECRET_USER_MESSAGE_BODY_DO_NOT_LOG"
	res, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
		DeviceID: testDev1,
		Events: []gen.EventEnvelope{
			{
				Type:           string(gen.EventTypeRunStarted),
				AccountID:      testAcctAcme,
				DeviceID:       testDev1,
				Seq:            1,
				Fence:          1,
				At:             now,
				BotID:          testBotAtlas,
				ConversationID: testConv1,
				RunID:          testRun1,
				Data:           mustMarshal(t, gen.RunStartedEvent{RunID: testRun1, Status: "running"}),
			},
			{
				Type:           string(gen.EventTypeMessageCreated),
				AccountID:      testAcctAcme,
				DeviceID:       testDev1,
				Seq:            2,
				Fence:          1,
				At:             now.Add(time.Second),
				BotID:          testBotAtlas,
				ConversationID: testConv1,
				RunID:          testRun1,
				Data: mustMarshal(t, gen.MessageCreatedEvent{
					ID:             testMsg1,
					Role:           "user",
					ConversationID: testConv1,
					RunID:          testRun1,
					Blocks:         []gen.EventMessageBlock{{Kind: "text", Text: secretMarker}},
				}),
			},
		},
	})
	if err != nil {
		t.Fatalf("IngestBatch: %v", err)
	}
	if res.Accepted != 2 {
		t.Fatalf("accepted = %d, want 2", res.Accepted)
	}

	var rm metricdata.ResourceMetrics
	if err := h.metricReader.Collect(ctx, &rm); err != nil {
		t.Fatalf("metricReader.Collect: %v", err)
	}

	var svcVersion string
	for _, kv := range rm.Resource.Attributes() {
		if kv.Key == semconv.ServiceVersionKey {
			svcVersion = kv.Value.AsString()
		}
	}
	if svcVersion != buildinfo.FullVersion() {
		t.Fatalf("service.version = %q, want %q", svcVersion, buildinfo.FullVersion())
	}

	foundMetric := false
	seenClasses := make(map[string]int64)
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != telemetry.MetricSyncEvents {
				continue
			}
			foundMetric = true
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("metric %s data = %T, want Sum[int64]", m.Name, m.Data)
			}
			for _, dp := range sum.DataPoints {
				for _, kv := range dp.Attributes.ToSlice() {
					if kv.Key != attribute.Key("type_class") {
						t.Fatalf("forbidden attribute on %s: %q=%q (only type_class allowed; zero entity IDs)",
							m.Name, kv.Key, kv.Value.AsString())
					}
					seenClasses[kv.Value.AsString()] += dp.Value
				}
			}
		}
	}
	if !foundMetric {
		t.Fatalf("metric %s not exported", telemetry.MetricSyncEvents)
	}
	if seenClasses["run"] != 1 || seenClasses["message"] != 1 {
		t.Fatalf("hugo.sync.events type_class counts = %v, want run=1 message=1", seenClasses)
	}

	// Verify structured tun.sync_ingest log fields and zero content leakage.
	rawLogs := h.logBuf.String()
	if strings.Contains(rawLogs, secretMarker) {
		t.Fatalf("structured log leaked message content: %s", rawLogs)
	}
	foundIngestLog := false
	for _, line := range strings.Split(strings.TrimSpace(rawLogs), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			continue
		}
		if entry["msg"] == syncingest.LogEvent &&
			entry["account_id"] == testAcctAcme &&
			entry["bot_id"] == testBotAtlas &&
			entry["run_id"] == testRun1 &&
			entry["outcome"] == "accepted" {
			foundIngestLog = true
			break
		}
	}
	if !foundIngestLog {
		t.Fatalf("expected structured %s log line with account_id/bot_id/run_id/outcome; got:\n%s",
			syncingest.LogEvent, rawLogs)
	}
}

// TestAC4_GapHandlingAllEventProjectionsStreamAndTenantIsolation verifies AC-4
// and deliverable 5: sequence gaps, out-of-order batches, projection of every
// table (messages, runs, tool_calls, approvals, routine_runs, memory_files,
// memory_journal, audit_events hash chain), tenant isolation, and WireApp.
func TestAC4_GapHandlingAllEventProjectionsStreamAndTenantIsolation(t *testing.T) {
	h := newTestHarness(t, false)
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	now := h.clock.Now()

	// 1. Sequence gap handling: ingest seq 1, 2 -> ack=2; then seq 4, 5 (gap at 3) -> ack stays 2;
	//    then seq 3 arrives -> ack jumps to 5.
	dur := int64(15)
	batch1 := []gen.EventEnvelope{
		{
			Type:           string(gen.EventTypeRunStarted),
			AccountID:      testAcctAcme,
			DeviceID:       testDev1,
			Seq:            1,
			Fence:          1,
			At:             now,
			BotID:          testBotAtlas,
			ConversationID: testConv1,
			RunID:          testRun1,
			Data:           mustMarshal(t, gen.RunStartedEvent{RunID: testRun1, Status: "running", Origin: "chat"}),
		},
		{
			Type:           string(gen.EventTypeToolStarted),
			AccountID:      testAcctAcme,
			DeviceID:       testDev1,
			Seq:            2,
			Fence:          1,
			At:             now.Add(time.Second),
			BotID:          testBotAtlas,
			ConversationID: testConv1,
			RunID:          testRun1,
			Data: mustMarshal(t, map[string]any{
				"call_id":  testTool1,
				"tool":     "email.send",
				"kind":     "write",
				"summary":  "send weekly update",
				"decision": "ask",
				"args":     map[string]any{"to": "team@acme.test"},
			}),
		},
	}
	r1, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{DeviceID: testDev1, Events: batch1})
	if err != nil {
		t.Fatalf("batch1: %v", err)
	}
	if r1.AckSeq != 2 {
		t.Fatalf("batch1 ack_seq = %d, want 2", r1.AckSeq)
	}

	// Gap batch (seqs 4, 5; seq 3 missing): approval.answered + tool.finished arrive before approval.requested.
	// Send seq 5 before seq 4 to verify intra-batch sorting too.
	batchGap := []gen.EventEnvelope{
		{
			Type:           string(gen.EventTypeToolFinished),
			AccountID:      testAcctAcme,
			DeviceID:       testDev1,
			Seq:            5,
			Fence:          1,
			At:             now.Add(4 * time.Second),
			BotID:          testBotAtlas,
			ConversationID: testConv1,
			RunID:          testRun1,
			Data: mustMarshal(t, gen.ToolFinishedEvent{
				CallID:     testTool1,
				Tool:       "email.send",
				Kind:       "write",
				Summary:    "send weekly update",
				Decision:   "allow",
				Outcome:    "ok",
				DurationMs: &dur,
				ResultRef:  "msg:sent:1",
			}),
		},
		{
			Type:           string(gen.EventTypeApprovalRequested),
			AccountID:      testAcctAcme,
			DeviceID:       testDev1,
			Seq:            4,
			Fence:          1,
			At:             now.Add(3 * time.Second),
			BotID:          testBotAtlas,
			ConversationID: testConv1,
			RunID:          testRun1,
			Data: mustMarshal(t, gen.ApprovalRequestedEvent{
				ID:         testAppr1,
				Kind:       "write",
				Summary:    "Approve sending email",
				ToolCallID: testTool1,
				Detail:     map[string]any{"recipient": "team@acme.test"},
			}),
		},
	}
	rGap, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{DeviceID: testDev1, Events: batchGap})
	if err != nil {
		t.Fatalf("batchGap: %v", err)
	}
	if rGap.Accepted != 2 || rGap.AckSeq != 2 {
		t.Fatalf("batchGap result = %+v, want accepted=2 ack_seq=2 (held back by gap at 3)", rGap)
	}

	// Fill gap seq=3 (message.created) -> ack_seq must jump from 2 to 5!
	rFill, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
		DeviceID: testDev1,
		Events: []gen.EventEnvelope{
			{
				Type:           string(gen.EventTypeMessageCreated),
				AccountID:      testAcctAcme,
				DeviceID:       testDev1,
				Seq:            3,
				Fence:          1,
				At:             now.Add(2 * time.Second),
				BotID:          testBotAtlas,
				ConversationID: testConv1,
				RunID:          testRun1,
				Data: mustMarshal(t, gen.MessageCreatedEvent{
					ID:             testMsg1,
					Role:           "assistant",
					ConversationID: testConv1,
					RunID:          testRun1,
					Blocks:         []gen.EventMessageBlock{{Kind: "text", Text: "Waiting for approval."}},
				}),
			},
		},
	})
	if err != nil {
		t.Fatalf("batchFill: %v", err)
	}
	if rFill.Accepted != 1 || rFill.AckSeq != 5 {
		t.Fatalf("batchFill result = %+v, want accepted=1 ack_seq=5", rFill)
	}

	// 2. Project remaining tables: approval.answered, routine.fired, routine.run.finished,
	//    memory.changed (rev 1 + rev 2), audit.appended (2 rows -> hash chain verified), run.finished.
	fireID := "fire-2026-12-12T18:00:00Z"
	batchProj := []gen.EventEnvelope{
		{
			Type:      string(gen.EventTypeApprovalAnswered),
			AccountID: testAcctAcme,
			DeviceID:  testDev1,
			Seq:       6,
			Fence:     1,
			At:        now.Add(5 * time.Second),
			BotID:     testBotAtlas,
			RunID:     testRun1,
			Data: mustMarshal(t, gen.ApprovalAnsweredEvent{
				ID:         testAppr1,
				Kind:       "write",
				Summary:    "Approve sending email",
				Answer:     "allow_once",
				AnsweredBy: testUserOwner,
				AnsweredAt: now.Add(5 * time.Second).Format(time.RFC3339Nano),
			}),
		},
		{
			Type:      string(gen.EventTypeRoutineFired),
			AccountID: testAcctAcme,
			DeviceID:  testDev1,
			Seq:       7,
			Fence:     1,
			At:        now.Add(6 * time.Second),
			BotID:     testBotAtlas,
			RunID:     testRun1,
			Data: mustMarshal(t, gen.RoutineFiredEvent{
				FireID:      fireID,
				RoutineID:   testRoutine1,
				TriggerID:   testTrigger1,
				Status:      "running",
				ScheduledAt: now.Format(time.RFC3339Nano),
			}),
		},
		{
			Type:      string(gen.EventTypeRoutineRunFinished),
			AccountID: testAcctAcme,
			DeviceID:  testDev1,
			Seq:       8,
			Fence:     1,
			At:        now.Add(7 * time.Second),
			BotID:     testBotAtlas,
			RunID:     testRun1,
			Data: mustMarshal(t, gen.RoutineRunFinishedEvent{
				FireID:    fireID,
				RoutineID: testRoutine1,
				Status:    "done",
			}),
		},
		{
			Type:      string(gen.EventTypeMemoryChanged),
			AccountID: testAcctAcme,
			DeviceID:  testDev1,
			Seq:       9,
			Fence:     1,
			At:        now.Add(8 * time.Second),
			BotID:     testBotAtlas,
			RunID:     testRun1,
			Data: mustMarshal(t, map[string]any{
				"path":      "notes/preferences.md",
				"rev":       1,
				"actor":     "bot",
				"operation": "write",
				"content":   "Prefers concise bullet summaries.",
			}),
		},
		{
			Type:      string(gen.EventTypeMemoryChanged),
			AccountID: testAcctAcme,
			DeviceID:  testDev1,
			Seq:       10,
			Fence:     1,
			At:        now.Add(9 * time.Second),
			BotID:     testBotAtlas,
			RunID:     testRun1,
			Data: mustMarshal(t, map[string]any{
				"path":         "notes/preferences.md",
				"rev":          2,
				"previous_rev": 1,
				"actor":        "bot",
				"operation":    "write",
				"content":      "Prefers concise bullet summaries in UTC-5.",
			}),
		},
		{
			Type:      string(gen.EventTypeAuditAppended),
			AccountID: testAcctAcme,
			DeviceID:  testDev1,
			Seq:       11,
			Fence:     1,
			At:        now.Add(10 * time.Second),
			BotID:     testBotAtlas,
			RunID:     testRun1,
			Data: mustMarshal(t, gen.AuditAppendedEvent{
				Action:  "tool.dispatch",
				Outcome: "allow",
				Actor:   "bot:atlas",
				Kind:    "write",
				Target:  "email.send",
				RuleID:  "rule-allow-email",
			}),
		},
		{
			Type:      string(gen.EventTypeAuditAppended),
			AccountID: testAcctAcme,
			DeviceID:  testDev1,
			Seq:       12,
			Fence:     1,
			At:        now.Add(11 * time.Second),
			BotID:     testBotAtlas,
			RunID:     testRun1,
			Data: mustMarshal(t, gen.AuditAppendedEvent{
				Action:  "memory.write",
				Outcome: "ok",
				Actor:   "bot:atlas",
				Kind:    "memory",
				Target:  "notes/preferences.md",
			}),
		},
		{
			Type:      string(gen.EventTypeRunFinished),
			AccountID: testAcctAcme,
			DeviceID:  testDev1,
			Seq:       13,
			Fence:     1,
			At:        now.Add(12 * time.Second),
			BotID:     testBotAtlas,
			RunID:     testRun1,
			Data: mustMarshal(t, gen.RunFinishedEvent{
				RunID:   testRun1,
				Status:  "done",
				EndedAt: now.Add(12 * time.Second).Format(time.RFC3339Nano),
				Usage: gen.EventRunUsage{
					InputTokens:  500,
					OutputTokens: 120,
					Model:        "claude-sonnet-4-6",
				},
			}),
		},
	}

	rProj, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{DeviceID: testDev1, Events: batchProj})
	if err != nil {
		t.Fatalf("batchProj: %v", err)
	}
	if rProj.Accepted != 8 || rProj.AckSeq != 13 {
		t.Fatalf("batchProj result = %+v, want accepted=8 ack_seq=13", rProj)
	}

	// Verify all projected tables.
	var runRow bots.Run
	if err := h.db.Where("id = ? AND account_id = ?", testRun1, testAcctAcme).Take(&runRow).Error; err != nil {
		t.Fatalf("load run: %v", err)
	}
	if runRow.Status != "done" || runRow.EndedAt == nil || runRow.Usage == nil {
		t.Fatalf("run projection mismatch: %+v", runRow)
	}

	var msgRow bots.Message
	if err := h.db.Where("id = ? AND account_id = ?", testMsg1, testAcctAcme).Take(&msgRow).Error; err != nil {
		t.Fatalf("load message: %v", err)
	}
	if msgRow.ConversationID != testConv1 || msgRow.Role != "assistant" {
		t.Fatalf("message projection mismatch: %+v", msgRow)
	}

	var toolRow bots.ToolCall
	if err := h.db.Where("id = ? AND account_id = ?", testTool1, testAcctAcme).Take(&toolRow).Error; err != nil {
		t.Fatalf("load tool_call: %v", err)
	}
	if toolRow.Tool != "email.send" || toolRow.Decision != "allow" || toolRow.DurationMS == nil || *toolRow.DurationMS != 15 || toolRow.ResultRef == nil || *toolRow.ResultRef != "msg:sent:1" {
		t.Fatalf("tool_call projection mismatch: %+v", toolRow)
	}

	var apprRow approvals.Approval
	if err := h.db.Where("id = ? AND account_id = ?", testAppr1, testAcctAcme).Take(&apprRow).Error; err != nil {
		t.Fatalf("load approval: %v", err)
	}
	if apprRow.Status != approvals.ApprovalStatusAnswered || apprRow.Answer == nil || *apprRow.Answer != "allow_once" || apprRow.AnsweredBy == nil || *apprRow.AnsweredBy != testUserOwner {
		t.Fatalf("approval projection mismatch: %+v", apprRow)
	}

	var rtnRow routines.RoutineRun
	if err := h.db.Where("fire_id = ? AND account_id = ?", fireID, testAcctAcme).Take(&rtnRow).Error; err != nil {
		t.Fatalf("load routine_run: %v", err)
	}
	if rtnRow.Status != "done" || rtnRow.RoutineID != testRoutine1 {
		t.Fatalf("routine_run projection mismatch: %+v", rtnRow)
	}

	var memFile bots.MemoryFile
	if err := h.db.Where("bot_id = ? AND path = ? AND account_id = ?", testBotAtlas, "notes/preferences.md", testAcctAcme).Take(&memFile).Error; err != nil {
		t.Fatalf("load memory_file: %v", err)
	}
	if memFile.Rev != 2 || !strings.Contains(memFile.Content, "UTC-5") {
		t.Fatalf("memory_file projection mismatch: %+v", memFile)
	}
	var journalCnt int64
	if err := h.db.Table("memory_journal").Where("account_id = ? AND bot_id = ?", testAcctAcme, testBotAtlas).Count(&journalCnt).Error; err != nil {
		t.Fatalf("count memory_journal: %v", err)
	}
	if journalCnt != 2 {
		t.Fatalf("memory_journal count = %d, want 2", journalCnt)
	}

	// Verify audit_events hash chain using approvals.AuditChain.Verify!
	var auditCnt int64
	if err := h.db.Table("audit_events").Where("account_id = ?", testAcctAcme).Count(&auditCnt).Error; err != nil {
		t.Fatalf("count audit_events: %v", err)
	}
	if auditCnt != 2 {
		t.Fatalf("audit_events count = %d, want 2", auditCnt)
	}
	if err := h.approvalsStore.AuditChain().Verify(ctx, testAcctAcme); err != nil {
		t.Fatalf("AuditChain.Verify failed on projected audit rows: %v", err)
	}

	// 3. Tenant isolation & revoked device enforcement.
	betaCtx := ports.WithAccount(context.Background(), testAcctBeta)
	if _, err := h.ing.IngestBatch(betaCtx, syncingest.BatchRequest{DeviceID: testDev1}); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant device ingest error = %v, want ErrNotFound", err)
	}
	if _, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
		DeviceID: testDev1,
		Events: []gen.EventEnvelope{
			{Type: string(gen.EventTypeRunStarted), AccountID: testAcctBeta, DeviceID: testDev1, Seq: 14, Fence: 1, Data: mustMarshal(t, gen.RunStartedEvent{RunID: testRun2})},
		},
	}); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("spoofed envelope account error = %v, want ErrConflict", err)
	}
	if _, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{DeviceID: testDevRev}); !errors.Is(err, syncingest.ErrDeviceRevoked) {
		t.Fatalf("revoked device ingest error = %v, want ErrDeviceRevoked", err)
	}

	// 4. Verify WireApp hooks tunnelhub.Hub on RoleHub (and is a no-op on RoleAPI).
	noExportOpts := app.WithTelemetryOptions(
		telemetry.WithEndpoint("http://127.0.0.1:1"),
		telemetry.WithExportTimeout(50*time.Millisecond),
		telemetry.WithMetricInterval(time.Hour),
		telemetry.WithLogWriter(io.Discard),
		telemetry.WithWarningWriter(io.Discard),
		telemetry.WithSetGlobal(false),
		telemetry.WithDisableRetry(),
	)
	cloudApp, err := app.New(context.Background(), app.Config{
		Role:        app.RoleHub,
		Env:         "test",
		ServiceName: "hugo-cloud-hub",
		BaseURL:     "https://hugo.localtest.me",
	}, noExportOpts, app.WithClock(h.clock), app.WithRegistrations(
		func(a *app.App) {
			a.Bus = h.bus
			a.Repos.Register("core.store", h.coreStore)
		},
		tunnelhub.WireApp,
		syncingest.WireApp,
	))
	if err != nil {
		t.Fatalf("app.New(RoleHub): %v", err)
	}
	defer func() { _ = cloudApp.Close(context.Background()) }()
	if raw, ok := cloudApp.Repos.Lookup(syncingest.RepoNameIngestor); !ok || raw == nil {
		t.Fatalf("WireApp did not register %s on RoleHub", syncingest.RepoNameIngestor)
	}
}

// TestAC_CR012_1_BotUsageRecordedDeduplicatesAndNeverDebitsCredits verifies AC-CR012-1:
// Replayed bot usage.recorded events deduplicate on (account_id, idempotency_key),
// preserve full token buckets, model_ref, call_kind, root_run_id, latency_ms,
// outcome, and estimated_provider_cost_micros, and NEVER debit credit_balances
// (billed_cost_micros = 0).
func TestAC_CR012_1_BotUsageRecordedDeduplicatesAndNeverDebitsCredits(t *testing.T) {
	h := newTestHarness(t, true)
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	now := h.clock.Now()

	const idemKey = "local:01J0000000000000000000DEV1:01J0000000000000000000RUN1:0:turn"
	step0 := 0

	byokData := mustMarshal(t, map[string]any{
		"account_id":            testAcctAcme,
		"idempotency_key":       idemKey,
		"kind":                  "llm",
		"call_kind":             "turn",
		"hosted_by":             "byok",
		"provider":              "anthropic",
		"model":                 "claude-sonnet-4-6",
		"model_ref":             "local:anthropic/claude-sonnet-4-6",
		"bot_id":                testBotAtlas,
		"conversation_id":       testConv1,
		"run_id":                testRun1,
		"root_run_id":           testRun1,
		"step_index":            step0,
		"input_tokens":          1000,
		"uncached_input_tokens": 1000,
		"cache_read_tokens":     2000,
		"cache_write_tokens":    500,
		"output_tokens":         400,
		"reasoning_tokens":      100,
		"latency_ms":            650,
		"outcome":               "ok",
	})

	localData := mustMarshal(t, map[string]any{
		"account_id":      testAcctAcme,
		"idempotency_key": "local:01J0000000000000000000DEV1:01J0000000000000000000RUN1:1:compaction",
		"kind":            "llm",
		"call_kind":       "compaction",
		"hosted_by":       "local",
		"provider":        "ollama",
		"model":           "llama3.2",
		"model_ref":       "local:ollama/llama3.2",
		"bot_id":          testBotAtlas,
		"run_id":          testRun1,
		"root_run_id":     testRun1,
		"input_tokens":    800,
		"output_tokens":   200,
		"latency_ms":      310,
		"outcome":         "ok",
	})

	// Forged cloud-billed event emitted by a bot must NEVER debit credit_balances.
	forgedCloudData := mustMarshal(t, map[string]any{
		"account_id":      testAcctAcme,
		"idempotency_key": "forged:cloud:1",
		"kind":            "llm",
		"call_kind":       "turn",
		"hosted_by":       "hugo_cloud",
		"provider":        "openai",
		"model":           "gpt-5",
		"input_tokens":    1_000_000,
		"output_tokens":   1_000_000,
	})

	res, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
		DeviceID: testDev1,
		Events: []gen.EventEnvelope{
			{
				Type:           string(gen.EventTypeUsageRecorded),
				AccountID:      testAcctAcme,
				DeviceID:       testDev1,
				Seq:            1,
				Fence:          1,
				At:             now,
				BotID:          testBotAtlas,
				ConversationID: testConv1,
				RunID:          testRun1,
				Data:           byokData,
			},
			{
				Type:      string(gen.EventTypeUsageRecorded),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       2,
				Fence:     1,
				At:        now.Add(time.Second),
				BotID:     testBotAtlas,
				RunID:     testRun1,
				Data:      localData,
			},
			{
				Type:      string(gen.EventTypeUsageRecorded),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       3,
				Fence:     1,
				At:        now.Add(2 * time.Second),
				BotID:     testBotAtlas,
				RunID:     testRun1,
				Data:      forgedCloudData,
			},
		},
	})
	if err != nil {
		t.Fatalf("IngestBatch usage.recorded: %v", err)
	}
	if res.Accepted != 3 || res.AckSeq != 3 {
		t.Fatalf("usage batch result = %+v, want accepted=3 ack_seq=3", res)
	}

	// Replay the same BYOK usage.recorded event on a NEW seq=4 with the SAME
	// idempotency_key to verify (account_id, idempotency_key) deduplication!
	resReplay, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
		DeviceID: testDev1,
		Events: []gen.EventEnvelope{
			{
				Type:           string(gen.EventTypeUsageRecorded),
				AccountID:      testAcctAcme,
				DeviceID:       testDev1,
				Seq:            4,
				Fence:          1,
				At:             now.Add(3 * time.Second),
				BotID:          testBotAtlas,
				ConversationID: testConv1,
				RunID:          testRun1,
				Data:           byokData,
			},
		},
	})
	if err != nil {
		t.Fatalf("IngestBatch replayed usage.recorded: %v", err)
	}
	if resReplay.Accepted != 1 || resReplay.AckSeq != 4 {
		t.Fatalf("replay batch result = %+v, want accepted=1 ack_seq=4", resReplay)
	}

	// Assert usage_ledger contains exactly 2 rows (1 BYOK + 1 local; 0 duplicates; 0 forged cloud).
	var ledgerRows []meter.UsageLedgerRow
	if err := h.db.Where("account_id = ?", testAcctAcme).Order("at ASC, id ASC").Find(&ledgerRows).Error; err != nil {
		t.Fatalf("query usage_ledger: %v", err)
	}
	if len(ledgerRows) != 2 {
		t.Fatalf("usage_ledger row count = %d, want 2 (got %+v)", len(ledgerRows), ledgerRows)
	}

	var byokRow, localRow *meter.UsageLedgerRow
	for i := range ledgerRows {
		r := &ledgerRows[i]
		switch r.HostedBy {
		case string(ports.HostedByBYOK):
			byokRow = r
		case string(ports.HostedByLocal):
			localRow = r
		default:
			t.Fatalf("unexpected hosted_by row in usage_ledger: %+v", r)
		}
	}
	if byokRow == nil || localRow == nil {
		t.Fatalf("missing expected byok or local row: byok=%v local=%v", byokRow, localRow)
	}

	if byokRow.BilledCostMicros != 0 {
		t.Fatalf("BYOK billed_cost_micros = %d, want 0", byokRow.BilledCostMicros)
	}
	if byokRow.EstimatedProviderCostMicros <= 0 {
		t.Fatalf("BYOK estimated_provider_cost_micros = %d, want > 0 from price_list", byokRow.EstimatedProviderCostMicros)
	}
	deref := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	derefI64 := func(p *int64) int64 {
		if p == nil {
			return 0
		}
		return *p
	}
	if deref(byokRow.ModelRef) != "local:anthropic/claude-sonnet-4-6" ||
		byokRow.CallKind != string(ports.CallKindTurn) ||
		deref(byokRow.RootRunID) != testRun1 ||
		byokRow.LatencyMS != 650 ||
		byokRow.Outcome != string(ports.UsageOutcomeOK) {
		t.Fatalf("BYOK metadata mismatch: %+v", byokRow)
	}
	if byokRow.UncachedInputTokens != 1000 ||
		byokRow.CacheReadTokens != 2000 ||
		byokRow.CacheWriteTokens != 500 ||
		derefI64(byokRow.OutputTokens) != 400 ||
		byokRow.ReasoningTokens != 100 {
		t.Fatalf("BYOK token buckets mismatch: uncached=%d cache_read=%d cache_write=%d out=%d reasoning=%d",
			byokRow.UncachedInputTokens, byokRow.CacheReadTokens, byokRow.CacheWriteTokens,
			derefI64(byokRow.OutputTokens), byokRow.ReasoningTokens)
	}

	if localRow.BilledCostMicros != 0 || localRow.EstimatedProviderCostMicros != 0 || localRow.CallKind != string(ports.CallKindCompaction) {
		t.Fatalf("local usage row mismatch: %+v", localRow)
	}

	// credit_balances must be completely untouched (5,000,000 micros).
	var balMicros int64
	if err := h.db.Table("credit_balances").Select("balance_micros").Where("account_id = ?", testAcctAcme).Take(&balMicros).Error; err != nil {
		t.Fatalf("read credit_balances: %v", err)
	}
	if balMicros != 5_000_000 {
		t.Fatalf("credit_balances.balance_micros = %d, want 5000000 (zero debit)", balMicros)
	}
}

// TestAC_CR012_2_FlyE2BComputeTransitionsAndHeartbeatsMeterIdempotently verifies AC-CR012-2:
// Fly and E2B running -> paused|stopped|gone transitions and BILLING_COMPUTE_HEARTBEAT_SEC
// windows record accurate seconds and billed_cost_micros idempotently, while local
// Docker companions record hosted_by=local ($0).
func TestAC_CR012_2_FlyE2BComputeTransitionsAndHeartbeatsMeterIdempotently(t *testing.T) {
	h := newTestHarness(t, true)
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	t0 := h.clock.Now().Truncate(time.Second)

	// Seed Fly, E2B, and local Docker computers.
	for _, comp := range []computers.Computer{
		{
			ID:        testCompFly,
			AccountID: testAcctAcme,
			Name:      "fly-worker-1",
			Provider:  "fly",
			Size:      "standard",
			State:     "stopped",
			Role:      "companion",
			CreatedAt: t0,
		},
		{
			ID:        testCompE2B,
			AccountID: testAcctAcme,
			Name:      "e2b-sandbox-1",
			Provider:  "e2b",
			Size:      "small",
			State:     "stopped",
			Role:      "companion",
			CreatedAt: t0,
		},
		{
			ID:        testCompDock,
			AccountID: testAcctAcme,
			Name:      "docker-local-1",
			Provider:  "docker",
			Size:      "local",
			State:     "stopped",
			Role:      "companion",
			CreatedAt: t0,
		},
	} {
		if err := h.db.Create(&comp).Error; err != nil {
			t.Fatalf("seed computer %s: %v", comp.ID, err)
		}
	}

	// Step 1: Start all three computers at t0 (stopped -> running; 0 seconds billed yet).
	_, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
		DeviceID: testDev1,
		Events: []gen.EventEnvelope{
			{
				Type:      string(gen.EventTypeComputerState),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       1,
				Fence:     1,
				At:        t0,
				Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: testCompFly, State: "running", PreviousState: "stopped", Provider: "fly"}),
			},
			{
				Type:      string(gen.EventTypeComputerState),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       2,
				Fence:     1,
				At:        t0,
				Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: testCompE2B, State: "running", PreviousState: "stopped", Provider: "e2b"}),
			},
			{
				Type:      string(gen.EventTypeComputerState),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       3,
				Fence:     1,
				At:        t0,
				Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: testCompDock, State: "running", PreviousState: "stopped", Provider: "docker"}),
			},
		},
	})
	if err != nil {
		t.Fatalf("start computers: %v", err)
	}

	// Step 2: Fly receives an event-driven heartbeat at t0 + 60s -> 60s @ 30 micros/s = 1800 micros.
	_, err = h.ing.IngestBatch(ctx, syncingest.BatchRequest{
		DeviceID: testDev1,
		Events: []gen.EventEnvelope{
			{
				Type:      string(gen.EventTypeComputerState),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       4,
				Fence:     1,
				At:        t0.Add(60 * time.Second),
				Data:      mustMarshal(t, map[string]any{"computer_id": testCompFly, "state": "running", "provider": "fly", "heartbeat": true}),
			},
		},
	})
	if err != nil {
		t.Fatalf("fly heartbeat 60s: %v", err)
	}

	// Step 3: Periodic cloud heartbeat sweeper runs at t0 + 120s:
	//   - Fly advances [t0+60s, t0+120s) -> 60s (1800 micros)
	//   - E2B advances [t0, t0+60s) and [t0+60s, t0+120s) -> 120s (3000 micros)
	//   - Docker advances [t0, t0+60s) and [t0+60s, t0+120s) -> 120s ($0 local)
	swept, err := h.ing.MeterRunningComputers(ctx, t0.Add(120*time.Second))
	if err != nil {
		t.Fatalf("MeterRunningComputers(t0+120s): %v", err)
	}
	if swept != 5 {
		t.Fatalf("MeterRunningComputers emitted %d windows, want 5 (1 fly + 2 e2b + 2 docker)", swept)
	}
	// Running the sweeper again at the exact same timestamp must emit 0 windows.
	sweptAgain, err := h.ing.MeterRunningComputers(ctx, t0.Add(120*time.Second))
	if err != nil {
		t.Fatalf("MeterRunningComputers repeat: %v", err)
	}
	if sweptAgain != 0 {
		t.Fatalf("repeat MeterRunningComputers emitted %d windows, want 0", sweptAgain)
	}

	// Step 4: Terminal state transitions:
	//   - Fly: running -> paused at t0 + 150s (+30s = 900 micros; total Fly = 150s = 4500 micros)
	//   - E2B: running -> gone at t0 + 140s (+20s = 500 micros; total E2B = 140s = 3500 micros)
	//   - Docker: running -> stopped at t0 + 135s (+15s = $0; total Docker = 135s = $0)
	_, err = h.ing.IngestBatch(ctx, syncingest.BatchRequest{
		DeviceID: testDev1,
		Events: []gen.EventEnvelope{
			{
				Type:      string(gen.EventTypeComputerState),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       5,
				Fence:     1,
				At:        t0.Add(150 * time.Second),
				Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: testCompFly, State: "paused", PreviousState: "running", Provider: "fly"}),
			},
			{
				Type:      string(gen.EventTypeComputerState),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       6,
				Fence:     1,
				At:        t0.Add(140 * time.Second),
				Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: testCompE2B, State: "gone", PreviousState: "running", Provider: "e2b"}),
			},
			{
				Type:      string(gen.EventTypeComputerState),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       7,
				Fence:     1,
				At:        t0.Add(135 * time.Second),
				Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: testCompDock, State: "stopped", PreviousState: "running", Provider: "docker"}),
			},
		},
	})
	if err != nil {
		t.Fatalf("terminal compute transitions: %v", err)
	}

	// Step 5: Replay Fly's final window on a NEW seq=8 with explicit window_start to prove
	// idempotency on key compute:<computer_id>:<window_start>.
	_, err = h.ing.IngestBatch(ctx, syncingest.BatchRequest{
		DeviceID: testDev1,
		Events: []gen.EventEnvelope{
			{
				Type:      string(gen.EventTypeComputerState),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       8,
				Fence:     1,
				At:        t0.Add(150 * time.Second),
				Data: mustMarshal(t, map[string]any{
					"computer_id":    testCompFly,
					"state":          "paused",
					"previous_state": "running",
					"provider":       "fly",
					"window_start":   t0.Add(120 * time.Second).Format(time.RFC3339),
					"window_end":     t0.Add(150 * time.Second).Format(time.RFC3339),
				}),
			},
		},
	})
	if err != nil {
		t.Fatalf("replayed compute transition: %v", err)
	}

	// Aggregate recorded compute usage rows per computer_id.
	var compRows []meter.UsageLedgerRow
	if err := h.db.Where("account_id = ? AND kind = ?", testAcctAcme, string(ports.UsageKindComputer)).
		Order("at ASC, id ASC").
		Find(&compRows).Error; err != nil {
		t.Fatalf("query usage_ledger(computer): %v", err)
	}

	type totals struct {
		secs     int64
		billed   int64
		hostedBy ports.HostedBy
		sku      string
	}
	byComp := make(map[string]*totals)
	for _, r := range compRows {
		if r.CallKind != string(ports.CallKindResource) {
			t.Fatalf("compute row call_kind = %q, want resource", r.CallKind)
		}
		compID := ""
		if r.ComputerID != nil {
			compID = strings.TrimSpace(*r.ComputerID)
		}
		idemKey := ""
		if r.IdempotencyKey != nil {
			idemKey = *r.IdempotencyKey
		}
		sku := ""
		if r.SKU != nil {
			sku = *r.SKU
		}
		var secs int64
		if r.Seconds != nil {
			secs = *r.Seconds
		}
		if !strings.HasPrefix(idemKey, "compute:"+compID+":") {
			t.Fatalf("compute row idempotency_key = %q, want prefix compute:%s:", idemKey, compID)
		}
		tot := byComp[compID]
		if tot == nil {
			tot = &totals{hostedBy: ports.HostedBy(r.HostedBy), sku: sku}
			byComp[compID] = tot
		}
		tot.secs += secs
		tot.billed += r.BilledCostMicros
	}

	flyTot := byComp[testCompFly]
	if flyTot == nil || flyTot.secs != 150 || flyTot.billed != 4500 || flyTot.hostedBy != ports.HostedByHugoCloud || flyTot.sku != "compute:fly:standard" {
		t.Fatalf("fly compute totals = %+v, want secs=150 billed=4500 hosted_by=hugo_cloud sku=compute:fly:standard", flyTot)
	}

	e2bTot := byComp[testCompE2B]
	if e2bTot == nil || e2bTot.secs != 140 || e2bTot.billed != 3500 || e2bTot.hostedBy != ports.HostedByHugoCloud || e2bTot.sku != "compute:e2b:small" {
		t.Fatalf("e2b compute totals = %+v, want secs=140 billed=3500 hosted_by=hugo_cloud sku=compute:e2b:small", e2bTot)
	}

	dockTot := byComp[testCompDock]
	if dockTot == nil || dockTot.secs != 135 || dockTot.billed != 0 || dockTot.hostedBy != ports.HostedByLocal {
		t.Fatalf("docker compute totals = %+v, want secs=135 billed=0 hosted_by=local", dockTot)
	}
}

// TestEndToEnd_TunnelHubYamuxSyncStream exercises SYNC-INGEST attached to a real
// tunnelhub.Hub over WebSocket + Ed25519 challenge-response + yamux sync stream.
func TestEndToEnd_TunnelHubYamuxSyncStream(t *testing.T) {
	h := newTestHarness(t, false)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Seed an Ed25519 device keypair directly in the devices table.
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	const devE2E = "01J000000000000000000DEVE2"
	if err := h.db.Create(&devices.Device{
		ID:        devE2E,
		AccountID: testAcctAcme,
		Name:      "e2e-bot-host",
		Kind:      devices.DeviceKindDesktop,
		PublicKey: pub,
		CreatedAt: h.clock.Now(),
	}).Error; err != nil {
		t.Fatalf("seed e2e device: %v", err)
	}

	hub := tunnelhub.New(tunnelhub.Config{
		Verifier:   authdevices.NewVerifier(authdevices.NewGORMDeviceLookup(h.db), nil),
		Bus:        h.bus,
		Clock:      h.clock,
		ServerName: "hugo.localtest.me",
		ReplicaID:  "hub-e2e-1",
	})
	defer func() { _ = hub.Close() }()
	hub.SetSyncStreamHandler(h.ing.HandleSyncStream)

	mux := http.NewServeMux()
	mux.Handle("/api/v1/tunnel", hub)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/v1/tunnel"
	ws, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		Subprotocols: []string{tunnelhub.Subprotocol},
	})
	if err != nil {
		t.Fatalf("websocket.Dial: %v", err)
	}
	defer func() { _ = ws.CloseNow() }()

	_, chalRaw, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("read challenge: %v", err)
	}
	var chal tunnelhub.ChallengeFrame
	if err := json.Unmarshal(chalRaw, &chal); err != nil {
		t.Fatalf("unmarshal challenge: %v", err)
	}
	nonceBytes, err := base64.StdEncoding.DecodeString(chal.Nonce)
	if err != nil {
		t.Fatalf("decode challenge nonce: %v", err)
	}
	sig, err := authdevices.SignChallenge(priv, nonceBytes, devE2E, chal.ServerName)
	if err != nil {
		t.Fatalf("SignChallenge: %v", err)
	}
	authRaw, err := json.Marshal(tunnelhub.AuthFrame{
		Type:      "auth",
		DeviceID:  devE2E,
		Signature: base64.StdEncoding.EncodeToString(sig),
		BotIDs:    []string{testBotAtlas},
	})
	if err != nil {
		t.Fatalf("marshal auth: %v", err)
	}
	if err := ws.Write(ctx, websocket.MessageText, authRaw); err != nil {
		t.Fatalf("write auth: %v", err)
	}
	_, readyRaw, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("read ready: %v", err)
	}
	var ready tunnelhub.ReadyFrame
	if err := json.Unmarshal(readyRaw, &ready); err != nil || ready.Type != "ready" {
		t.Fatalf("unexpected ready frame: raw=%s err=%v", string(readyRaw), err)
	}

	// Bot acts as yamux.Server and opens a bot -> cloud sync stream.
	netConn := websocket.NetConn(ctx, ws, websocket.MessageBinary)
	ycfg := yamux.DefaultConfig()
	ycfg.LogOutput = io.Discard
	ymxSrv, err := yamux.Server(netConn, ycfg)
	if err != nil {
		t.Fatalf("yamux.Server: %v", err)
	}
	defer func() { _ = ymxSrv.Close() }()

	stream, err := ymxSrv.Open()
	if err != nil {
		t.Fatalf("yamux.Open sync stream: %v", err)
	}
	defer func() { _ = stream.Close() }()

	frame := syncingest.SyncFrame{
		Type: syncingest.FrameTypeEvents,
		Events: []gen.EventEnvelope{
			{
				Type:           string(gen.EventTypeRunStarted),
				AccountID:      testAcctAcme,
				DeviceID:       devE2E,
				Seq:            1,
				Fence:          1,
				At:             h.clock.Now(),
				BotID:          testBotAtlas,
				ConversationID: testConv1,
				RunID:          testRun1,
				Data:           mustMarshal(t, gen.RunStartedEvent{RunID: testRun1, Status: "running", Origin: "chat"}),
			},
			{
				Type:           string(gen.EventTypeMessageCreated),
				AccountID:      testAcctAcme,
				DeviceID:       devE2E,
				Seq:            2,
				Fence:          1,
				At:             h.clock.Now().Add(time.Second),
				BotID:          testBotAtlas,
				ConversationID: testConv1,
				RunID:          testRun1,
				Data: mustMarshal(t, gen.MessageCreatedEvent{
					ID:             testMsg1,
					Role:           "assistant",
					ConversationID: testConv1,
					RunID:          testRun1,
					Blocks:         []gen.EventMessageBlock{{Kind: "text", Text: "Synced via yamux!"}},
				}),
			},
		},
	}
	rawFrame, err := json.Marshal(frame)
	if err != nil {
		t.Fatalf("marshal frame: %v", err)
	}
	if _, err := stream.Write(append(rawFrame, '\n')); err != nil {
		t.Fatalf("write sync frame over yamux: %v", err)
	}

	ackLine, err := bufio.NewReader(stream).ReadBytes('\n')
	if err != nil {
		t.Fatalf("read ack over yamux: %v", err)
	}
	var ack syncingest.AckFrame
	if err := json.Unmarshal(ackLine, &ack); err != nil {
		t.Fatalf("unmarshal ack: %v", err)
	}
	if ack.Type != syncingest.FrameTypeAck || ack.AckSeq != 2 || ack.Accepted != 2 {
		t.Fatalf("yamux ack = %+v, want type=ack ack_seq=2 accepted=2", ack)
	}

	// Verify rows landed in device_events, runs, and messages.
	var devEvtCnt int64
	if err := h.db.Table("device_events").Where("device_id = ? AND account_id = ?", devE2E, testAcctAcme).Count(&devEvtCnt).Error; err != nil {
		t.Fatalf("count device_events: %v", err)
	}
	if devEvtCnt != 2 {
		t.Fatalf("device_events count for %s = %d, want 2", devE2E, devEvtCnt)
	}
	var msg bots.Message
	if err := h.db.Where("id = ? AND account_id = ?", testMsg1, testAcctAcme).Take(&msg).Error; err != nil {
		t.Fatalf("load synced message: %v", err)
	}
}

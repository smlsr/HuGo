package conflict_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/hugo-ai/hugo/api/gen"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	cloudapp "github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/sync/commands"
	"github.com/hugo-ai/hugo/internal/sync/conflict"
	"github.com/hugo-ai/hugo/internal/sync/ingest"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	testAcctAcme   = "01J0000000000000000000ACME"
	testAcctGlobex = "01J00000000000000000GLOBEX"
	testBotAtlas   = "01J000000000000000000ATLAS"
	testDeviceA    = "01J0000000000000000000DEVA"
	testDeviceB    = "01J0000000000000000000DEVB"
	testUserOwner  = "01J000000000000000000OWNER"
)

type fixedClock struct {
	mu sync.RWMutex
	t  time.Time
}

func newFixedClock(t time.Time) *fixedClock {
	return &fixedClock{t: t.UTC()}
}

func (c *fixedClock) Now() time.Time {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.t
}

func (c *fixedClock) After(d time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	ch <- c.Now().Add(d)
	return ch
}

func (c *fixedClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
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

func waitForCondition(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out after %s waiting for %s", timeout, desc)
}

func connectCommandPipe(
	t *testing.T,
	queue *commands.Queue,
	inbox *commands.Inbox,
	accountID, deviceID string,
) func() {
	t.Helper()
	cloudConn, botConn := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_ = queue.ServeStream(ctx, accountID, deviceID, cloudConn)
		_ = cloudConn.Close()
	}()
	go func() {
		defer wg.Done()
		_ = inbox.RunStream(ctx, accountID, deviceID, botConn)
		_ = botConn.Close()
	}()

	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			_ = cloudConn.Close()
			_ = botConn.Close()
			wg.Wait()
		})
	}
	t.Cleanup(stop)
	return stop
}

type sqliteCloudFixture struct {
	coreStore *corestore.Store
	botStore  *bots.Store
	devStore  *devices.Store
	sqlDB     *sql.DB
	dbFile    string
	queue     *commands.Queue
	bus       *fakes.MemoryBus
	clock     *fixedClock
}

func openSQLiteCloudFixture(t *testing.T) *sqliteCloudFixture {
	t.Helper()
	ctx := context.Background()
	clk := newFixedClock(time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC))

	dbFile := filepath.Join(t.TempDir(), "conflict_cloud.db")
	cs, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbFile,
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })

	sqlDB, err := cs.DB().DB()
	if err != nil {
		t.Fatalf("cs.DB().DB(): %v", err)
	}
	if err := cs.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}
	runner, err := migrate.New(migrate.DialectSQLite, sqlDB)
	if err != nil {
		t.Fatalf("migrate.New: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		t.Fatalf("migrate Up: %v", err)
	}
	if err := devices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("MigrateSQLiteCloudTables: %v", err)
	}

	gormDB := cs.DB()

	devStore, err := devices.NewStore(gormDB, devices.DialectSQLite, devices.WithClock(clk))
	if err != nil {
		t.Fatalf("devices.NewStore: %v", err)
	}
	botStore, err := bots.New(gormDB, bots.DialectSQLite, bots.WithClock(clk))
	if err != nil {
		t.Fatalf("bots.New: %v", err)
	}

	// Seed accounts, devices, and bot Atlas at version 4.
	now := clk.Now().UTC()
	for _, acct := range []corestore.Account{
		{ID: testAcctAcme, Slug: "acme", Name: "Acme Robotics", PlanID: "pro", CreatedAt: now},
		{ID: testAcctGlobex, Slug: "globex", Name: "Globex Corp", PlanID: "pro", CreatedAt: now},
	} {
		if err := gormDB.Create(&acct).Error; err != nil {
			t.Fatalf("seed account %s: %v", acct.ID, err)
		}
	}

	acmeCtx := ports.WithAccount(ctx, testAcctAcme)
	for _, devID := range []string{testDeviceA, testDeviceB} {
		if err := devStore.Devices.Put(acmeCtx, devices.Device{
			ID:        devID,
			AccountID: testAcctAcme,
			Name:      "Device " + devID,
			Kind:      "desktop",
			PublicKey: []byte("ed25519-pub-" + devID),
			CreatedAt: now,
		}); err != nil {
			t.Fatalf("seed device %s: %v", devID, err)
		}
	}

	if err := botStore.Bots().Put(acmeCtx, bots.Bot{
		ID:           testBotAtlas,
		AccountID:    testAcctAcme,
		Name:         "Atlas",
		Instructions: "Cloud instructions v4 — authoritative cloud policy",
		Models:       bots.JSON(`{"default":"cloud:auto"}`),
		Placement:    "host",
		ApprovalMode: "balanced",
		MemoryOn:     true,
		Version:      4,
		CreatedAt:    now,
	}); err != nil {
		t.Fatalf("seed bot Atlas: %v", err)
	}

	bus := fakes.NewMemoryBus(clk)
	queue, err := commands.NewQueue(commands.QueueConfig{
		Store: commands.NewDeviceCommandStore(devStore.Commands),
		Bus:   bus,
		Clock: clk,
	})
	if err != nil {
		t.Fatalf("commands.NewQueue: %v", err)
	}

	return &sqliteCloudFixture{
		coreStore: cs,
		botStore:  botStore,
		devStore:  devStore,
		sqlDB:     sqlDB,
		dbFile:    dbFile,
		queue:     queue,
		bus:       bus,
		clock:     clk,
	}
}

type botDeviceFixture struct {
	deviceID  string
	configs   *conflict.MemoryConfigStore
	conflicts *conflict.MemoryConflictStore
	inbox     *commands.Inbox
}

func newBotDeviceFixture(t *testing.T, deviceID string, clk ports.Clock) *botDeviceFixture {
	t.Helper()
	cfgStore := conflict.NewMemoryConfigStore()
	confStore := conflict.NewMemoryConflictStore()
	reg := commands.NewRegistry()
	if err := conflict.RegisterBotAppliers(reg, conflict.BotApplierConfig{
		Configs:   cfgStore,
		Conflicts: confStore,
		Clock:     clk,
	}); err != nil {
		t.Fatalf("RegisterBotAppliers(%s): %v", deviceID, err)
	}
	inbox, err := commands.NewInbox(commands.InboxConfig{
		Registry: reg,
		Store:    commands.NewMemoryInboxStore(),
		Clock:    clk,
	})
	if err != nil {
		t.Fatalf("NewInbox(%s): %v", deviceID, err)
	}
	return &botDeviceFixture{
		deviceID:  deviceID,
		configs:   cfgStore,
		conflicts: confStore,
		inbox:     inbox,
	}
}

// TestAC1_OfflineEditMismatchKeepsCloudAndCreatesConflictCard verifies AC-1:
// Given instructions edited offline at base version 3 while the cloud is at 4,
// when synced, then the cloud keeps version 4 and a conflict card with both
// texts is created, a `config_conflict` command carrying both versions is
// enqueued and delivered to the bot, a `config.conflict` AsyncAPI event is
// published on ports.Bus, and structured `tun.sync_conflict` logs emit with
// zero secret/content leakage.
func TestAC1_OfflineEditMismatchKeepsCloudAndCreatesConflictCard(t *testing.T) {
	fx := openSQLiteCloudFixture(t)
	ctx := ports.WithAccount(context.Background(), testAcctAcme)

	var logBuf syncBuffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	spanExporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(spanExporter))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	conflictStore := conflict.NewMemoryConflictStore()
	configStore := conflict.NewBotRepoConfigStore(fx.botStore.Bots())

	detector, err := conflict.NewDetector(conflict.DetectorConfig{
		Configs:        configStore,
		Conflicts:      conflictStore,
		Commands:       fx.queue,
		Tx:             fx.botStore,
		Bus:            fx.bus,
		Clock:          fx.clock,
		Logger:         logger,
		TracerProvider: tp,
	})
	if err != nil {
		t.Fatalf("NewDetector: %v", err)
	}

	// Subscribe to config.conflict AsyncAPI event stream on ports.Bus.
	conflictSub, err := fx.bus.Subscribe(ctx, string(gen.EventTypeConfigConflict))
	if err != nil {
		t.Fatalf("bus.Subscribe(config.conflict): %v", err)
	}
	defer func() { _ = conflictSub.Unsubscribe() }()

	acctSub, err := fx.bus.Subscribe(ctx, conflict.AccountEventsTopic(testAcctAcme))
	if err != nil {
		t.Fatalf("bus.Subscribe(events.<acct>): %v", err)
	}
	defer func() { _ = acctSub.Unsubscribe() }()

	const (
		offlineText = "Offline instructions from v3 — secret-content-marker-XYZ"
		cloudText   = "Cloud instructions v4 — authoritative cloud policy"
	)

	// Device A was offline at base_version 3 and edited Atlas's instructions.
	devA := newBotDeviceFixture(t, testDeviceA, fx.clock)
	if err := devA.configs.Seed(ctx, conflict.ConfigObject{
		ObjectType: conflict.ObjectTypeBot,
		ID:         testBotAtlas,
		Field:      "instructions",
		Version:    3,
		Text:       offlineText,
	}); err != nil {
		t.Fatalf("seed devA local config: %v", err)
	}

	// Build a canonical AsyncAPI `config.changed` event envelope with
	// base_version=3 and instructions edited offline.
	rawData, err := json.Marshal(map[string]any{
		"object_type":  "bot",
		"id":           testBotAtlas,
		"version":      4,
		"base_version": 3,
		"operation":    "update",
		"changed_by":   testUserOwner,
		"instructions": offlineText,
	})
	if err != nil {
		t.Fatalf("marshal event data: %v", err)
	}
	env := gen.EventEnvelope{
		Type:      string(gen.EventTypeConfigChanged),
		AccountID: testAcctAcme,
		DeviceID:  testDeviceA,
		Seq:       17,
		Fence:     1,
		At:        fx.clock.Now().UTC(),
		BotID:     testBotAtlas,
		Data:      rawData,
	}

	res, err := detector.ProcessEvent(ctx, env)
	if err != nil {
		t.Fatalf("ProcessEvent: %v", err)
	}

	// 1. Outcome is conflict and cloud keeps version 4 untouched.
	if res.Outcome != conflict.OutcomeConflict {
		t.Fatalf("outcome = %q, want %q", res.Outcome, conflict.OutcomeConflict)
	}
	if res.Version != 4 {
		t.Fatalf("res.Version = %d, want 4", res.Version)
	}
	cloudBot, err := fx.botStore.Bots().Get(ctx, testBotAtlas)
	if err != nil {
		t.Fatalf("Bots.Get after conflict: %v", err)
	}
	if cloudBot.Version != 4 {
		t.Fatalf("cloud bot version = %d, want 4", cloudBot.Version)
	}
	if cloudBot.Instructions != cloudText {
		t.Fatalf("cloud bot instructions = %q, want %q", cloudBot.Instructions, cloudText)
	}

	// 2. Conflict card created with both versions and both texts.
	if res.Card == nil {
		t.Fatalf("expected ConflictCard, got nil")
	}
	card := res.Card
	if card.Status != conflict.CardStatusOpen {
		t.Fatalf("card.Status = %q, want open", card.Status)
	}
	if card.BaseVersion != 3 || card.CloudVersion != 4 || card.LocalVersion != 4 {
		t.Fatalf("unexpected card versions: base=%d local=%d cloud=%d", card.BaseVersion, card.LocalVersion, card.CloudVersion)
	}
	if card.LocalText != offlineText {
		t.Fatalf("card.LocalText = %q, want %q", card.LocalText, offlineText)
	}
	if card.CloudText != cloudText {
		t.Fatalf("card.CloudText = %q, want %q", card.CloudText, cloudText)
	}

	// 3. `config_conflict` command enqueued carrying both versions.
	if res.Command == nil {
		t.Fatalf("expected enqueued config_conflict command, got nil")
	}
	if res.Command.Type != conflict.CommandTypeConfigConflict {
		t.Fatalf("command type = %q, want %q", res.Command.Type, conflict.CommandTypeConfigConflict)
	}
	var cmdPayload conflict.ConflictCommandPayload
	if err := json.Unmarshal(res.Command.Payload, &cmdPayload); err != nil {
		t.Fatalf("unmarshal config_conflict command payload: %v", err)
	}
	if cmdPayload.CardID != card.ID || cmdPayload.BaseVersion != 3 || cmdPayload.CloudVersion != 4 ||
		cmdPayload.LocalText != offlineText || cmdPayload.CloudText != cloudText {
		t.Fatalf("unexpected config_conflict command payload: %+v", cmdPayload)
	}

	// Connect Device A over sync stream and confirm it receives and stores the
	// conflict card locally without clobbering its local offline text.
	stopA := connectCommandPipe(t, fx.queue, devA.inbox, testAcctAcme, testDeviceA)
	defer stopA()

	waitForCondition(t, 2*time.Second, "device A receives config_conflict card", func() bool {
		c, gErr := devA.conflicts.GetCard(ctx, card.ID)
		return gErr == nil && c.ID == card.ID
	})
	botCard, err := devA.conflicts.GetCard(ctx, card.ID)
	if err != nil {
		t.Fatalf("devA.conflicts.GetCard: %v", err)
	}
	if botCard.LocalText != offlineText || botCard.CloudText != cloudText {
		t.Fatalf("bot conflict card texts mismatch: local=%q cloud=%q", botCard.LocalText, botCard.CloudText)
	}
	devALocal, err := devA.configs.GetConfig(ctx, conflict.ObjectTypeBot, testBotAtlas)
	if err != nil {
		t.Fatalf("devA local config lookup: %v", err)
	}
	if devALocal.Text != offlineText {
		t.Fatalf("devA local text was unexpectedly overwritten: %q", devALocal.Text)
	}

	// 4. Canonical AsyncAPI `config.conflict` event published on ports.Bus.
	select {
	case msg := <-conflictSub.Messages():
		var published gen.EventEnvelope
		if err := json.Unmarshal(msg.Payload, &published); err != nil {
			t.Fatalf("unmarshal bus config.conflict envelope: %v", err)
		}
		if published.Type != string(gen.EventTypeConfigConflict) {
			t.Fatalf("published type = %q, want config.conflict", published.Type)
		}
		var evData gen.ConfigConflictEvent
		if err := json.Unmarshal(published.Data, &evData); err != nil {
			t.Fatalf("unmarshal ConfigConflictEvent: %v", err)
		}
		if evData.ObjectType != "bot" || evData.ID != testBotAtlas || evData.RemoteVersion != 4 || evData.BaseVersion == nil || *evData.BaseVersion != 3 {
			t.Fatalf("unexpected ConfigConflictEvent: %+v", evData)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for config.conflict event on ports.Bus")
	}

	select {
	case msg := <-acctSub.Messages():
		var published gen.EventEnvelope
		if err := json.Unmarshal(msg.Payload, &published); err != nil {
			t.Fatalf("unmarshal account stream event: %v", err)
		}
		if published.Type != string(gen.EventTypeConfigConflict) {
			t.Fatalf("account stream event type = %q, want config.conflict", published.Type)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for config.conflict event on account topic")
	}

	// 5. Replaying the same (device_id, seq) event is idempotent.
	dupRes, err := detector.ProcessEvent(ctx, env)
	if err != nil {
		t.Fatalf("duplicate ProcessEvent: %v", err)
	}
	if dupRes.Outcome != conflict.OutcomeDuplicate || dupRes.Card == nil || dupRes.Card.ID != card.ID {
		t.Fatalf("expected duplicate outcome referencing card %s, got %+v", card.ID, dupRes)
	}
	cards, err := detector.ListCards(ctx, conflict.CardFilter{})
	if err != nil {
		t.Fatalf("ListCards: %v", err)
	}
	if len(cards) != 1 {
		t.Fatalf("expected 1 conflict card after duplicate replay, got %d", len(cards))
	}

	// 6. Structured log `tun.sync_conflict` carries required metadata and NEVER
	// logs config text/content.
	logs := logBuf.String()
	if !strings.Contains(logs, `"msg":"`+conflict.LogEvent+`"`) {
		t.Fatalf("missing structured log event %q in logs:\n%s", conflict.LogEvent, logs)
	}
	if !strings.Contains(logs, `"account_id":"`+testAcctAcme+`"`) ||
		!strings.Contains(logs, `"bot_id":"`+testBotAtlas+`"`) ||
		!strings.Contains(logs, `"outcome":"conflict_detected"`) ||
		!strings.Contains(logs, `"version":"`+buildinfo.FullVersion()+`"`) ||
		!strings.Contains(logs, `"commit":"`+buildinfo.ShortHash()+`"`) {
		t.Fatalf("structured log missing required fields:\n%s", logs)
	}
	if strings.Contains(logs, "secret-content-marker-XYZ") || strings.Contains(logs, "authoritative cloud policy") {
		t.Fatalf("structured log leaked config text:\n%s", logs)
	}

	// 7. Matching base_version fast-forwards cleanly without creating a conflict.
	matchRes, err := detector.Evaluate(ctx, conflict.ConfigEvent{
		DeviceID:    testDeviceB,
		Seq:         1,
		BotID:       testBotAtlas,
		ObjectType:  conflict.ObjectTypeBot,
		ObjectID:    testBotAtlas,
		BaseVersion: 4,
		Text:        "Clean update at base v4 -> v5",
	})
	if err != nil {
		t.Fatalf("Evaluate matching base_version: %v", err)
	}
	if matchRes.Outcome != conflict.OutcomeApplied || matchRes.Version != 5 {
		t.Fatalf("matching Evaluate = %+v, want applied v5", matchRes)
	}
}

// TestAC2_ResolveMineTheirsMergedConvergesBothDevices verifies AC-2:
// Given the person picks `mine` (and also covering `theirs`, `merged`,
// Idempotency-Key replay/conflict, and stale-cloud protection), when resolved,
// then version 5 holds the chosen text and both devices converge.
func TestAC2_ResolveMineTheirsMergedConvergesBothDevices(t *testing.T) {
	const (
		offlineText = "Offline instructions edited at v3"
		cloudText   = "Cloud instructions v4 — authoritative cloud policy"
		mergedText  = "Merged instructions combining offline v3 and cloud v4"
	)

	t.Run("mine_converges_both_devices_and_idempotency_key", func(t *testing.T) {
		fx := openSQLiteCloudFixture(t)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)

		conflictStore := conflict.NewMemoryConflictStore()
		configStore := conflict.NewBotRepoConfigStore(fx.botStore.Bots())

		detector, err := conflict.NewDetector(conflict.DetectorConfig{
			Configs:   configStore,
			Conflicts: conflictStore,
			Commands:  fx.queue,
			Tx:        fx.botStore,
			Bus:       fx.bus,
			Clock:     fx.clock,
		})
		if err != nil {
			t.Fatalf("NewDetector: %v", err)
		}

		resolver, err := conflict.NewResolver(conflict.ResolverConfig{
			Configs:   configStore,
			Conflicts: conflictStore,
			Commands:  fx.queue,
			Devices:   conflict.NewDeviceRepoLister(fx.devStore.Devices),
			Tx:        fx.botStore,
			Bus:       fx.bus,
			Clock:     fx.clock,
		})
		if err != nil {
			t.Fatalf("NewResolver: %v", err)
		}

		// Device A (offline at v3) and Device B (online at cloud v4).
		devA := newBotDeviceFixture(t, testDeviceA, fx.clock)
		devB := newBotDeviceFixture(t, testDeviceB, fx.clock)
		if err := devA.configs.Seed(ctx, conflict.ConfigObject{
			ObjectType: conflict.ObjectTypeBot,
			ID:         testBotAtlas,
			Field:      "instructions",
			Version:    3,
			Text:       offlineText,
		}); err != nil {
			t.Fatalf("seed devA: %v", err)
		}
		if err := devB.configs.Seed(ctx, conflict.ConfigObject{
			ObjectType: conflict.ObjectTypeBot,
			ID:         testBotAtlas,
			Field:      "instructions",
			Version:    4,
			Text:       cloudText,
		}); err != nil {
			t.Fatalf("seed devB: %v", err)
		}

		// Step 1: Trigger conflict card (base v3 vs cloud v4).
		evalRes, err := detector.Evaluate(ctx, conflict.ConfigEvent{
			DeviceID:    testDeviceA,
			Seq:         10,
			BotID:       testBotAtlas,
			ObjectType:  conflict.ObjectTypeBot,
			ObjectID:    testBotAtlas,
			BaseVersion: 3,
			Text:        offlineText,
		})
		if err != nil || evalRes.Outcome != conflict.OutcomeConflict || evalRes.Card == nil {
			t.Fatalf("Evaluate conflict setup failed: res=%+v err=%v", evalRes, err)
		}
		cardID := evalRes.Card.ID

		// Subscribe to `config.changed` on ports.Bus before resolving.
		changedSub, err := fx.bus.Subscribe(ctx, string(gen.EventTypeConfigChanged))
		if err != nil {
			t.Fatalf("bus.Subscribe(config.changed): %v", err)
		}
		defer func() { _ = changedSub.Unsubscribe() }()

		// Connect both devices over live command streams.
		stopA := connectCommandPipe(t, fx.queue, devA.inbox, testAcctAcme, testDeviceA)
		defer stopA()
		stopB := connectCommandPipe(t, fx.queue, devB.inbox, testAcctAcme, testDeviceB)
		defer stopB()

		// Step 2: Person picks `mine` with an Idempotency-Key.
		resolveRes, err := resolver.Resolve(ctx, conflict.ResolveRequest{
			CardID:         cardID,
			Choice:         conflict.ChoiceMine,
			Actor:          testUserOwner,
			IdempotencyKey: "resolve-mine-001",
		})
		if err != nil {
			t.Fatalf("Resolve(mine): %v", err)
		}
		if resolveRes.Replayed {
			t.Fatalf("first Resolve should not be marked Replayed")
		}
		if resolveRes.Version != 5 {
			t.Fatalf("resolved version = %d, want 5", resolveRes.Version)
		}
		if resolveRes.Object.Text != offlineText {
			t.Fatalf("resolved text = %q, want %q", resolveRes.Object.Text, offlineText)
		}
		if resolveRes.Card.Status != conflict.CardStatusResolved || resolveRes.Card.Resolution == nil {
			t.Fatalf("card not marked resolved: %+v", resolveRes.Card)
		}
		if resolveRes.Card.Resolution.Choice != conflict.ChoiceMine || resolveRes.Card.Resolution.ResolvedVersion != 5 {
			t.Fatalf("unexpected card resolution: %+v", resolveRes.Card.Resolution)
		}

		// Cloud DB holds version 5 with the offline text.
		cloudBot, err := fx.botStore.Bots().Get(ctx, testBotAtlas)
		if err != nil {
			t.Fatalf("cloud Bots.Get after resolve: %v", err)
		}
		if cloudBot.Version != 5 || cloudBot.Instructions != offlineText {
			t.Fatalf("cloud bot = (v%d, %q), want (v5, %q)", cloudBot.Version, cloudBot.Instructions, offlineText)
		}

		// Both Device A and Device B converge onto version 5 with offlineText!
		waitForCondition(t, 2*time.Second, "device A converges to v5", func() bool {
			obj, gErr := devA.configs.GetConfig(ctx, conflict.ObjectTypeBot, testBotAtlas)
			return gErr == nil && obj.Version == 5 && obj.Text == offlineText
		})
		waitForCondition(t, 2*time.Second, "device B converges to v5", func() bool {
			obj, gErr := devB.configs.GetConfig(ctx, conflict.ObjectTypeBot, testBotAtlas)
			return gErr == nil && obj.Version == 5 && obj.Text == offlineText
		})

		// Device A's local copy of the conflict card is also marked resolved.
		waitForCondition(t, 2*time.Second, "device A conflict card marked resolved", func() bool {
			c, gErr := devA.conflicts.GetCard(ctx, cardID)
			return gErr == nil && c.Status == conflict.CardStatusResolved
		})

		// Canonical AsyncAPI `config.changed` event (v5, base v4) published.
		select {
		case msg := <-changedSub.Messages():
			var env gen.EventEnvelope
			if err := json.Unmarshal(msg.Payload, &env); err != nil {
				t.Fatalf("unmarshal config.changed envelope: %v", err)
			}
			var ev gen.ConfigChangedEvent
			if err := json.Unmarshal(env.Data, &ev); err != nil {
				t.Fatalf("unmarshal ConfigChangedEvent: %v", err)
			}
			if ev.ObjectType != "bot" || ev.ID != testBotAtlas || ev.Version != 5 || ev.BaseVersion != 4 {
				t.Fatalf("unexpected ConfigChangedEvent: %+v", ev)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for config.changed event after Resolve")
		}

		// Idempotency-Key replay with identical payload returns the same v5
		// result without bumping to v6 or enqueuing duplicate commands.
		replayRes, err := resolver.Resolve(ctx, conflict.ResolveRequest{
			CardID:         cardID,
			Choice:         conflict.ChoiceMine,
			Actor:          testUserOwner,
			IdempotencyKey: "resolve-mine-001",
		})
		if err != nil {
			t.Fatalf("idempotent replay Resolve: %v", err)
		}
		if !replayRes.Replayed || replayRes.Version != 5 || replayRes.Object.Text != offlineText {
			t.Fatalf("unexpected replay result: %+v", replayRes)
		}
		cloudBotAfterReplay, err := fx.botStore.Bots().Get(ctx, testBotAtlas)
		if err != nil {
			t.Fatalf("Bots.Get after replay: %v", err)
		}
		if cloudBotAfterReplay.Version != 5 {
			t.Fatalf("replay bumped cloud version to %d, want 5", cloudBotAfterReplay.Version)
		}

		// Reusing the same Idempotency-Key with a DIFFERENT choice fails with
		// ErrIdempotencyKeyReuse (ports.ErrConflict).
		if _, err := resolver.Resolve(ctx, conflict.ResolveRequest{
			CardID:         cardID,
			Choice:         conflict.ChoiceTheirs,
			Actor:          testUserOwner,
			IdempotencyKey: "resolve-mine-001",
		}); !errors.Is(err, conflict.ErrIdempotencyKeyReuse) || !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("Idempotency-Key reuse err = %v, want ErrIdempotencyKeyReuse", err)
		}

		// Resolving the already-resolved card with a new key fails with
		// ErrAlreadyResolved (ports.ErrConflict).
		if _, err := resolver.Resolve(ctx, conflict.ResolveRequest{
			CardID:         cardID,
			Choice:         conflict.ChoiceTheirs,
			Actor:          testUserOwner,
			IdempotencyKey: "resolve-second-attempt",
		}); !errors.Is(err, conflict.ErrAlreadyResolved) || !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("second Resolve err = %v, want ErrAlreadyResolved", err)
		}
	})

	t.Run("theirs_converges_both_devices_to_cloud_text", func(t *testing.T) {
		fx := openSQLiteCloudFixture(t)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)

		conflictStore := conflict.NewMemoryConflictStore()
		configStore := conflict.NewBotRepoConfigStore(fx.botStore.Bots())
		detector, _ := conflict.NewDetector(conflict.DetectorConfig{
			Configs:   configStore,
			Conflicts: conflictStore,
			Commands:  fx.queue,
			Clock:     fx.clock,
		})
		resolver, _ := conflict.NewResolver(conflict.ResolverConfig{
			Configs:   configStore,
			Conflicts: conflictStore,
			Commands:  fx.queue,
			Devices:   conflict.NewDeviceRepoLister(fx.devStore.Devices),
			Clock:     fx.clock,
		})

		devA := newBotDeviceFixture(t, testDeviceA, fx.clock)
		devB := newBotDeviceFixture(t, testDeviceB, fx.clock)
		_ = devA.configs.Seed(ctx, conflict.ConfigObject{ObjectType: conflict.ObjectTypeBot, ID: testBotAtlas, Version: 3, Text: offlineText})
		_ = devB.configs.Seed(ctx, conflict.ConfigObject{ObjectType: conflict.ObjectTypeBot, ID: testBotAtlas, Version: 4, Text: cloudText})

		evalRes, err := detector.Evaluate(ctx, conflict.ConfigEvent{
			DeviceID:    testDeviceA,
			Seq:         1,
			ObjectType:  conflict.ObjectTypeBot,
			ObjectID:    testBotAtlas,
			BaseVersion: 3,
			Text:        offlineText,
		})
		if err != nil || evalRes.Card == nil {
			t.Fatalf("setup conflict: %v", err)
		}

		stopA := connectCommandPipe(t, fx.queue, devA.inbox, testAcctAcme, testDeviceA)
		defer stopA()
		stopB := connectCommandPipe(t, fx.queue, devB.inbox, testAcctAcme, testDeviceB)
		defer stopB()

		res, err := resolver.Resolve(ctx, conflict.ResolveRequest{
			CardID:         evalRes.Card.ID,
			Choice:         conflict.ChoiceTheirs,
			Actor:          testUserOwner,
			IdempotencyKey: "resolve-theirs-001",
		})
		if err != nil {
			t.Fatalf("Resolve(theirs): %v", err)
		}
		if res.Version != 5 || res.Object.Text != cloudText {
			t.Fatalf("Resolve(theirs) = (v%d, %q), want (v5, %q)", res.Version, res.Object.Text, cloudText)
		}

		waitForCondition(t, 2*time.Second, "device A converges to cloud text v5", func() bool {
			obj, gErr := devA.configs.GetConfig(ctx, conflict.ObjectTypeBot, testBotAtlas)
			return gErr == nil && obj.Version == 5 && obj.Text == cloudText
		})
		waitForCondition(t, 2*time.Second, "device B converges to cloud text v5", func() bool {
			obj, gErr := devB.configs.GetConfig(ctx, conflict.ObjectTypeBot, testBotAtlas)
			return gErr == nil && obj.Version == 5 && obj.Text == cloudText
		})
	})

	t.Run("merged_converges_both_devices_and_rejects_empty_merged", func(t *testing.T) {
		fx := openSQLiteCloudFixture(t)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)

		conflictStore := conflict.NewMemoryConflictStore()
		configStore := conflict.NewBotRepoConfigStore(fx.botStore.Bots())
		detector, _ := conflict.NewDetector(conflict.DetectorConfig{
			Configs:   configStore,
			Conflicts: conflictStore,
			Commands:  fx.queue,
			Clock:     fx.clock,
		})
		resolver, _ := conflict.NewResolver(conflict.ResolverConfig{
			Configs:   configStore,
			Conflicts: conflictStore,
			Commands:  fx.queue,
			Devices:   conflict.NewDeviceRepoLister(fx.devStore.Devices),
			Clock:     fx.clock,
		})

		devA := newBotDeviceFixture(t, testDeviceA, fx.clock)
		devB := newBotDeviceFixture(t, testDeviceB, fx.clock)
		_ = devA.configs.Seed(ctx, conflict.ConfigObject{ObjectType: conflict.ObjectTypeBot, ID: testBotAtlas, Version: 3, Text: offlineText})
		_ = devB.configs.Seed(ctx, conflict.ConfigObject{ObjectType: conflict.ObjectTypeBot, ID: testBotAtlas, Version: 4, Text: cloudText})

		evalRes, err := detector.Evaluate(ctx, conflict.ConfigEvent{
			DeviceID:    testDeviceA,
			Seq:         1,
			ObjectType:  conflict.ObjectTypeBot,
			ObjectID:    testBotAtlas,
			BaseVersion: 3,
			Text:        offlineText,
		})
		if err != nil || evalRes.Card == nil {
			t.Fatalf("setup conflict: %v", err)
		}

		// Empty merged text must fail validation.
		if _, err := resolver.Resolve(ctx, conflict.ResolveRequest{
			CardID: evalRes.Card.ID,
			Choice: conflict.ChoiceMerged,
		}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("empty merged err = %v, want ErrInvalidInput", err)
		}

		stopA := connectCommandPipe(t, fx.queue, devA.inbox, testAcctAcme, testDeviceA)
		defer stopA()
		stopB := connectCommandPipe(t, fx.queue, devB.inbox, testAcctAcme, testDeviceB)
		defer stopB()

		res, err := resolver.Resolve(ctx, conflict.ResolveRequest{
			CardID:         evalRes.Card.ID,
			Choice:         conflict.ChoiceMerged,
			MergedText:     mergedText,
			Actor:          testUserOwner,
			IdempotencyKey: "resolve-merged-001",
		})
		if err != nil {
			t.Fatalf("Resolve(merged): %v", err)
		}
		if res.Version != 5 || res.Object.Text != mergedText {
			t.Fatalf("Resolve(merged) = (v%d, %q), want (v5, %q)", res.Version, res.Object.Text, mergedText)
		}

		waitForCondition(t, 2*time.Second, "device A converges to merged v5", func() bool {
			obj, gErr := devA.configs.GetConfig(ctx, conflict.ObjectTypeBot, testBotAtlas)
			return gErr == nil && obj.Version == 5 && obj.Text == mergedText
		})
		waitForCondition(t, 2*time.Second, "device B converges to merged v5", func() bool {
			obj, gErr := devB.configs.GetConfig(ctx, conflict.ObjectTypeBot, testBotAtlas)
			return gErr == nil && obj.Version == 5 && obj.Text == mergedText
		})
	})

	t.Run("cloud_version_changed_before_resolve_returns_conflict", func(t *testing.T) {
		fx := openSQLiteCloudFixture(t)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)

		conflictStore := conflict.NewMemoryConflictStore()
		configStore := conflict.NewBotRepoConfigStore(fx.botStore.Bots())
		detector, _ := conflict.NewDetector(conflict.DetectorConfig{
			Configs:   configStore,
			Conflicts: conflictStore,
			Commands:  fx.queue,
			Clock:     fx.clock,
		})
		resolver, _ := conflict.NewResolver(conflict.ResolverConfig{
			Configs:   configStore,
			Conflicts: conflictStore,
			Commands:  fx.queue,
			Clock:     fx.clock,
		})

		evalRes, err := detector.Evaluate(ctx, conflict.ConfigEvent{
			DeviceID:    testDeviceA,
			Seq:         1,
			ObjectType:  conflict.ObjectTypeBot,
			ObjectID:    testBotAtlas,
			BaseVersion: 3,
			Text:        offlineText,
		})
		if err != nil || evalRes.Card == nil {
			t.Fatalf("setup conflict: %v", err)
		}

		// Another cloud edit advances Atlas from v4 -> v5 before resolution.
		if err := configStore.PutConfigIfVersion(ctx, conflict.ConfigObject{
			ObjectType: conflict.ObjectTypeBot,
			ID:         testBotAtlas,
			Version:    5,
			Text:       "Newer cloud edit v5",
		}, 4); err != nil {
			t.Fatalf("advance cloud to v5: %v", err)
		}

		if _, err := resolver.Resolve(ctx, conflict.ResolveRequest{
			CardID: evalRes.Card.ID,
			Choice: conflict.ChoiceMine,
		}); !errors.Is(err, conflict.ErrVersionChanged) || !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("Resolve after concurrent cloud move err = %v, want ErrVersionChanged", err)
		}

		// Cloud copy remains at v5 untouched and conflict card stays open.
		cur, err := configStore.GetConfig(ctx, conflict.ObjectTypeBot, testBotAtlas)
		if err != nil || cur.Version != 5 || cur.Text != "Newer cloud edit v5" {
			t.Fatalf("cloud state corrupted: cur=%+v err=%v", cur, err)
		}
		card, err := conflictStore.GetCard(ctx, evalRes.Card.ID)
		if err != nil || card.Status != conflict.CardStatusOpen {
			t.Fatalf("card should remain open on ErrVersionChanged: card=%+v err=%v", card, err)
		}
	})
}

// TestAC3_TenantIsolationConcurrencyAndIntegration verifies AC-3 / NFR-1:
// tenant isolation (404/ErrNotFound across tenants), race-free concurrent
// resolution under -race, SYNC-INGEST -> bus -> SYNC-CONFLICT integration,
// and WireCloud/WireBot composition root wiring.
func TestAC3_TenantIsolationConcurrencyAndIntegration(t *testing.T) {
	t.Run("tenant_isolation_and_input_validation", func(t *testing.T) {
		clk := newFixedClock(time.Date(2026, 12, 12, 18, 30, 0, 0, time.UTC))
		cfgStore := conflict.NewMemoryConfigStore()
		confStore := conflict.NewMemoryConflictStore()
		queue, _ := commands.NewQueue(commands.QueueConfig{Store: commands.NewMemoryStore(clk), Clock: clk})

		detector, err := conflict.NewDetector(conflict.DetectorConfig{
			Configs:   cfgStore,
			Conflicts: confStore,
			Commands:  queue,
			Clock:     clk,
		})
		if err != nil {
			t.Fatalf("NewDetector: %v", err)
		}
		resolver, err := conflict.NewResolver(conflict.ResolverConfig{
			Configs:   cfgStore,
			Conflicts: confStore,
			Commands:  queue,
			Clock:     clk,
		})
		if err != nil {
			t.Fatalf("NewResolver: %v", err)
		}

		// Missing account fails closed.
		if _, err := detector.Evaluate(context.Background(), conflict.ConfigEvent{
			DeviceID: testDeviceA, ObjectType: conflict.ObjectTypeBot, ObjectID: testBotAtlas, BaseVersion: 1,
		}); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("missing account Evaluate err = %v, want ErrMissingAccount", err)
		}
		if _, err := resolver.Resolve(context.Background(), conflict.ResolveRequest{
			CardID: "card-1", Choice: conflict.ChoiceMine,
		}); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("missing account Resolve err = %v, want ErrMissingAccount", err)
		}

		acmeCtx := ports.WithAccount(context.Background(), testAcctAcme)
		globexCtx := ports.WithAccount(context.Background(), testAcctGlobex)

		_ = cfgStore.Seed(acmeCtx, conflict.ConfigObject{
			ObjectType: conflict.ObjectTypeBot,
			ID:         testBotAtlas,
			Version:    4,
			Text:       "Acme v4",
		})
		res, err := detector.Evaluate(acmeCtx, conflict.ConfigEvent{
			DeviceID:    testDeviceA,
			Seq:         1,
			ObjectType:  conflict.ObjectTypeBot,
			ObjectID:    testBotAtlas,
			BaseVersion: 3,
			Text:        "Acme offline v3",
		})
		if err != nil || res.Card == nil {
			t.Fatalf("acme conflict setup: %v", err)
		}

		// Cross-tenant reads and resolves return ports.ErrNotFound (no leak).
		if _, err := detector.GetCard(globexCtx, res.Card.ID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("cross-tenant GetCard err = %v, want ErrNotFound", err)
		}
		if _, err := resolver.Resolve(globexCtx, conflict.ResolveRequest{
			CardID: res.Card.ID,
			Choice: conflict.ChoiceMine,
		}); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("cross-tenant Resolve err = %v, want ErrNotFound", err)
		}

		// Spoofed envelope account_id returns ports.ErrConflict.
		if _, err := detector.ProcessEvent(globexCtx, gen.EventEnvelope{
			Type:      string(gen.EventTypeConfigChanged),
			AccountID: testAcctAcme,
			DeviceID:  testDeviceA,
			Seq:       2,
			Data:      json.RawMessage(`{"object_type":"bot","id":"` + testBotAtlas + `","version":4,"base_version":3}`),
		}); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("spoofed ProcessEvent err = %v, want ErrConflict", err)
		}
	})

	t.Run("concurrent_resolve_same_key_and_distinct_keys_race_safe", func(t *testing.T) {
		clk := newFixedClock(time.Date(2026, 12, 12, 18, 45, 0, 0, time.UTC))
		acmeCtx := ports.WithAccount(context.Background(), testAcctAcme)

		// Case A: 16 concurrent callers with the SAME Idempotency-Key ->
		// exactly 1 primary commit (v5) and 15 replays, version stays 5.
		cfgA := conflict.NewMemoryConfigStore()
		confA := conflict.NewMemoryConflictStore()
		qA, _ := commands.NewQueue(commands.QueueConfig{Store: commands.NewMemoryStore(clk), Clock: clk})
		detA, _ := conflict.NewDetector(conflict.DetectorConfig{Configs: cfgA, Conflicts: confA, Commands: qA, Clock: clk})
		resA, _ := conflict.NewResolver(conflict.ResolverConfig{Configs: cfgA, Conflicts: confA, Commands: qA, Clock: clk})

		_ = cfgA.Seed(acmeCtx, conflict.ConfigObject{ObjectType: conflict.ObjectTypeBot, ID: testBotAtlas, Version: 4, Text: "Cloud v4"})
		evA, err := detA.Evaluate(acmeCtx, conflict.ConfigEvent{
			DeviceID: testDeviceA, Seq: 1, ObjectType: conflict.ObjectTypeBot, ObjectID: testBotAtlas, BaseVersion: 3, Text: "Offline v3",
		})
		if err != nil || evA.Card == nil {
			t.Fatalf("setup race case A: %v", err)
		}

		const workers = 16
		var (
			wg        sync.WaitGroup
			primaries atomic.Int32
			replays   atomic.Int32
			errsA     atomic.Int32
		)
		startCh := make(chan struct{})
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-startCh
				out, rErr := resA.Resolve(acmeCtx, conflict.ResolveRequest{
					CardID:         evA.Card.ID,
					Choice:         conflict.ChoiceMine,
					IdempotencyKey: "shared-race-key",
				})
				if rErr != nil {
					errsA.Add(1)
					return
				}
				if out.Version != 5 {
					errsA.Add(1)
					return
				}
				if out.Replayed {
					replays.Add(1)
				} else {
					primaries.Add(1)
				}
			}()
		}
		close(startCh)
		wg.Wait()

		if errsA.Load() != 0 || primaries.Load() != 1 || replays.Load() != workers-1 {
			t.Fatalf("same-key race: primaries=%d replays=%d errs=%d", primaries.Load(), replays.Load(), errsA.Load())
		}

		// Case B: 16 concurrent callers with DISTINCT keys -> exactly 1 wins
		// (v5) and 15 receive ErrAlreadyResolved.
		cfgB := conflict.NewMemoryConfigStore()
		confB := conflict.NewMemoryConflictStore()
		qB, _ := commands.NewQueue(commands.QueueConfig{Store: commands.NewMemoryStore(clk), Clock: clk})
		detB, _ := conflict.NewDetector(conflict.DetectorConfig{Configs: cfgB, Conflicts: confB, Commands: qB, Clock: clk})
		resB, _ := conflict.NewResolver(conflict.ResolverConfig{Configs: cfgB, Conflicts: confB, Commands: qB, Clock: clk})

		_ = cfgB.Seed(acmeCtx, conflict.ConfigObject{ObjectType: conflict.ObjectTypeBot, ID: testBotAtlas, Version: 4, Text: "Cloud v4"})
		evB, err := detB.Evaluate(acmeCtx, conflict.ConfigEvent{
			DeviceID: testDeviceA, Seq: 1, ObjectType: conflict.ObjectTypeBot, ObjectID: testBotAtlas, BaseVersion: 3, Text: "Offline v3",
		})
		if err != nil || evB.Card == nil {
			t.Fatalf("setup race case B: %v", err)
		}

		var (
			winners      atomic.Int32
			alreadyCount atomic.Int32
			otherErrs    atomic.Int32
		)
		startB := make(chan struct{})
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-startB
				out, rErr := resB.Resolve(acmeCtx, conflict.ResolveRequest{
					CardID:         evB.Card.ID,
					Choice:         conflict.ChoiceMine,
					IdempotencyKey: "distinct-key-" + string(rune('a'+idx)),
				})
				switch {
				case rErr == nil && out.Version == 5:
					winners.Add(1)
				case errors.Is(rErr, conflict.ErrAlreadyResolved):
					alreadyCount.Add(1)
				default:
					otherErrs.Add(1)
				}
			}(i)
		}
		close(startB)
		wg.Wait()

		if winners.Load() != 1 || alreadyCount.Load() != workers-1 || otherErrs.Load() != 0 {
			t.Fatalf("distinct-key race: winners=%d already=%d otherErrs=%d", winners.Load(), alreadyCount.Load(), otherErrs.Load())
		}
	})

	t.Run("sync_ingest_bus_to_conflict_detector_and_app_wiring", func(t *testing.T) {
		fx := openSQLiteCloudFixture(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		acmeCtx := ports.WithAccount(ctx, testAcctAcme)

		// Wire SYNC-INGEST on the same SQLite DB & ports.Bus.
		ingestor, err := ingest.New(ingest.Config{
			DB:    fx.botStore.DB(),
			Bus:   fx.bus,
			Clock: fx.clock,
		})
		if err != nil {
			t.Fatalf("ingest.New: %v", err)
		}

		confStore := conflict.NewMemoryConflictStore()
		cfgStore := conflict.NewBotRepoConfigStore(fx.botStore.Bots())
		detector, err := conflict.NewDetector(conflict.DetectorConfig{
			Configs:   cfgStore,
			Conflicts: confStore,
			Commands:  fx.queue,
			Bus:       fx.bus,
			Clock:     fx.clock,
		})
		if err != nil {
			t.Fatalf("NewDetector: %v", err)
		}

		subDone := make(chan error, 1)
		go func() {
			subDone <- detector.RunBusSubscriber(ctx)
		}()
		// Brief yield so bus subscription is active before ingest publishes.
		time.Sleep(25 * time.Millisecond)

		rawData, _ := json.Marshal(map[string]any{
			"object_type":  "bot",
			"id":           testBotAtlas,
			"version":      4,
			"base_version": 3,
			"operation":    "update",
			"instructions": "Offline ingest instructions v3",
		})
		batchRes, err := ingestor.IngestBatch(acmeCtx, ingest.BatchRequest{
			DeviceID: testDeviceA,
			Events: []gen.EventEnvelope{{
				Type:      string(gen.EventTypeConfigChanged),
				AccountID: testAcctAcme,
				DeviceID:  testDeviceA,
				Seq:       1,
				Fence:     1,
				At:        fx.clock.Now().UTC(),
				BotID:     testBotAtlas,
				Data:      rawData,
			}},
		})
		if err != nil || batchRes.Accepted != 1 {
			t.Fatalf("IngestBatch: res=%+v err=%v", batchRes, err)
		}

		waitForCondition(t, 2*time.Second, "detector creates conflict card from synced ingest event", func() bool {
			cards, lErr := detector.ListCards(acmeCtx, conflict.CardFilter{Status: conflict.CardStatusOpen})
			return lErr == nil && len(cards) == 1
		})

		unacked, err := fx.queue.ListUnacked(acmeCtx, testDeviceA, 10)
		if err != nil || len(unacked) != 1 || unacked[0].Type != conflict.CommandTypeConfigConflict {
			t.Fatalf("expected 1 config_conflict command for device A, got %+v err=%v", unacked, err)
		}

		cancel()
		<-subDone

		// Composition root wiring smoke checks for hugo-cloud and hugod.
		noExportOpts := cloudapp.WithTelemetryOptions(
			telemetry.WithEndpoint("http://127.0.0.1:1"),
			telemetry.WithExportTimeout(50*time.Millisecond),
			telemetry.WithMetricInterval(time.Hour),
			telemetry.WithLogWriter(io.Discard),
			telemetry.WithWarningWriter(io.Discard),
			telemetry.WithSetGlobal(false),
			telemetry.WithDisableRetry(),
		)
		ca, err := cloudapp.New(
			context.Background(),
			cloudapp.Config{
				Role:        cloudapp.RoleHub,
				ServiceName: "hugo-cloud-hub-conflict-test",
				ListenAddr:  "127.0.0.1:0",
			},
			noExportOpts,
			cloudapp.WithRegistrations(
				func(a *cloudapp.App) {
					a.Bus = fx.bus
					a.Clock = fx.clock
					a.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
				},
				commands.WireCloud,
				conflict.WireCloud,
			),
		)
		if err != nil {
			t.Fatalf("cloudapp.New: %v", err)
		}
		t.Cleanup(func() { _ = ca.Close(context.Background()) })
		if conflict.DetectorFromApp(ca) == nil || conflict.ResolverFromApp(ca) == nil {
			t.Fatal("WireCloud did not register Detector and Resolver on cloud App.Repos")
		}

		ba := &botapp.App{
			Bus:   fx.bus,
			Clock: fx.clock,
		}
		if err := commands.WireBot(ba); err != nil {
			t.Fatalf("commands.WireBot: %v", err)
		}
		if err := conflict.WireBot(ba); err != nil {
			t.Fatalf("conflict.WireBot: %v", err)
		}
		reg := commands.RegistryFromApp(ba)
		if reg == nil || !reg.Has(conflict.CommandTypeConfigConflict) || !reg.Has(conflict.CommandTypeConfigApply) {
			t.Fatal("WireBot did not register config_conflict and config.apply appliers")
		}
	})
}

// --- Round 1 Bugbot regression tests (8 findings) ---

func noExportCloudOpts() cloudapp.Option {
	return cloudapp.WithTelemetryOptions(
		telemetry.WithEndpoint("http://127.0.0.1:1"),
		telemetry.WithExportTimeout(50*time.Millisecond),
		telemetry.WithMetricInterval(time.Hour),
		telemetry.WithLogWriter(io.Discard),
		telemetry.WithWarningWriter(io.Discard),
		telemetry.WithSetGlobal(false),
		telemetry.WithDisableRetry(),
	)
}

type flakyCommands struct {
	mu      sync.Mutex
	inner   ports.Commands
	failErr map[string]error
	calls   map[string]int
}

func newFlakyCommands(inner ports.Commands) *flakyCommands {
	return &flakyCommands{
		inner:   inner,
		failErr: make(map[string]error),
		calls:   make(map[string]int),
	}
}

func (f *flakyCommands) SetError(deviceID string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err == nil {
		delete(f.failErr, deviceID)
		return
	}
	f.failErr[deviceID] = err
}

func (f *flakyCommands) Calls(deviceID string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[deviceID]
}

func (f *flakyCommands) Enqueue(ctx context.Context, deviceID, cmdType string, payload json.RawMessage) (ports.Command, error) {
	f.mu.Lock()
	f.calls[deviceID]++
	err := f.failErr[deviceID]
	f.mu.Unlock()
	if err != nil {
		return ports.Command{}, err
	}
	return f.inner.Enqueue(ctx, deviceID, cmdType, payload)
}

type failingResolveConflictStore struct {
	conflict.ConflictStore
	failErr error
}

func (f *failingResolveConflictStore) ResolveCardIfOpen(ctx context.Context, cardID string, res conflict.Resolution) (conflict.ConflictCard, error) {
	return conflict.ConflictCard{}, f.failErr
}

// Finding 1 (HIGH): WireBot persists config_conflict cards and config.apply
// bot updates durably into hugod's SQLite store across daemon restarts.
func TestBugbotR1_1_WireBotSQLitePersistence(t *testing.T) {
	ctx := context.Background()
	acmeCtx := ports.WithAccount(ctx, testAcctAcme)
	clk := newFixedClock(time.Date(2026, 12, 12, 19, 0, 0, 0, time.UTC))

	dir := t.TempDir()
	dbPath := filepath.Join(dir, "hugod.db")
	openBotApp := func() *botapp.App {
		a, err := botapp.New(ctx, botapp.Config{
			DataDir:          dir,
			SQLiteDSN:        dbPath,
			InstallToken:     "test-install-token-r1-1",
			DisableTelemetry: true,
			Clock:            clk,
			Logger:           slog.New(slog.NewTextHandler(io.Discard, nil)),
			Registrars:       []func(*botapp.App) error{commands.WireBot, conflict.WireBot},
		})
		if err != nil {
			t.Fatalf("botapp.New: %v", err)
		}
		return a
	}

	app1 := openBotApp()
	if err := app1.Repos.Bots.Put(acmeCtx, botapp.BotRecord{
		ID:           testBotAtlas,
		AccountID:    testAcctAcme,
		Name:         "Atlas",
		Instructions: "Original local instructions v4",
		ModelsJSON:   "{}",
		Placement:    "host",
		ApprovalMode: "balanced",
		MemoryOn:     true,
		Version:      4,
		CreatedAt:    clk.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed hugod bot: %v", err)
	}

	reg1 := commands.RegistryFromApp(app1)
	if reg1 == nil {
		t.Fatal("expected commands registry on app1")
	}
	conflictApplier, ok := reg1.Lookup(conflict.CommandTypeConfigConflict)
	if !ok {
		t.Fatal("missing config_conflict applier")
	}
	rawConfPayload, _ := json.Marshal(conflict.ConflictCommandPayload{
		CardID:       "card-bot-sqlite-1",
		ObjectType:   conflict.ObjectTypeBot,
		ObjectID:     testBotAtlas,
		Field:        "instructions",
		BaseVersion:  3,
		LocalVersion: 4,
		CloudVersion: 4,
		LocalText:    "Local offline draft",
		CloudText:    "Cloud authoritative v4",
		Summary:      "conflict card persisted to hugod SQLite",
		CreatedAt:    clk.Now().UTC(),
	})
	res, err := conflictApplier(acmeCtx, ports.Command{
		AccountID: testAcctAcme,
		DeviceID:  testDeviceA,
		CSeq:      1,
		Type:      conflict.CommandTypeConfigConflict,
		Payload:   rawConfPayload,
	})
	if err != nil || res.Rejected {
		t.Fatalf("config_conflict apply failed: res=%+v err=%v", res, err)
	}

	// Simulate full hugod restart by closing app1 and reopening app2 on the same SQLite DB.
	if err := app1.Close(ctx); err != nil {
		t.Fatalf("close app1: %v", err)
	}

	app2 := openBotApp()
	confStore2 := conflict.BotConflictStoreFromApp(app2)
	if confStore2 == nil {
		t.Fatal("expected durable BotConflictStoreFromApp on app2")
	}
	persistedCard, err := confStore2.GetCard(acmeCtx, "card-bot-sqlite-1")
	if err != nil {
		t.Fatalf("conflict card did not survive hugod restart: %v", err)
	}
	if persistedCard.Status != conflict.CardStatusOpen || persistedCard.LocalText != "Local offline draft" {
		t.Fatalf("unexpected persisted conflict card after restart: %+v", persistedCard)
	}

	// Apply config.apply for both a bot record and a non-bot MCP config object.
	reg2 := commands.RegistryFromApp(app2)
	applyApplier, ok := reg2.Lookup(conflict.CommandTypeConfigApply)
	if !ok {
		t.Fatal("missing config.apply applier")
	}
	rawBotApply, _ := json.Marshal(conflict.ConfigApplyCommandPayload{
		CardID:      "card-bot-sqlite-1",
		ObjectType:  conflict.ObjectTypeBot,
		ObjectID:    testBotAtlas,
		Field:       "instructions",
		BaseVersion: 4,
		Version:     5,
		Text:        "Cloud resolved instructions v5",
		Snapshot:    json.RawMessage(`{"approval_mode":"strict"}`),
		Choice:      conflict.ChoiceMerged,
		ResolvedBy:  testUserOwner,
		ResolvedAt:  clk.Now().UTC(),
	})
	res, err = applyApplier(acmeCtx, ports.Command{
		AccountID: testAcctAcme,
		DeviceID:  testDeviceA,
		CSeq:      2,
		Type:      conflict.CommandTypeConfigApply,
		Payload:   rawBotApply,
	})
	if err != nil || res.Rejected {
		t.Fatalf("config.apply bot failed: res=%+v err=%v", res, err)
	}

	rawMCPApply, _ := json.Marshal(conflict.ConfigApplyCommandPayload{
		ObjectType:  conflict.ObjectTypeMCPServer,
		ObjectID:    "mcp-github",
		Field:       "config",
		BaseVersion: 0,
		Version:     2,
		Text:        "https://mcp.example.test",
		Snapshot:    json.RawMessage(`{"enabled":true}`),
		Choice:      conflict.ChoiceTheirs,
		ResolvedBy:  testUserOwner,
		ResolvedAt:  clk.Now().UTC(),
	})
	res, err = applyApplier(acmeCtx, ports.Command{
		AccountID: testAcctAcme,
		DeviceID:  testDeviceA,
		CSeq:      3,
		Type:      conflict.CommandTypeConfigApply,
		Payload:   rawMCPApply,
	})
	if err != nil || res.Rejected {
		t.Fatalf("config.apply mcp_server failed: res=%+v err=%v", res, err)
	}

	if err := app2.Close(ctx); err != nil {
		t.Fatalf("close app2: %v", err)
	}

	// Reopen app3 and confirm durable convergence in SQLite bots table,
	// sync_conflict_cards, and sync_config_objects across restart.
	app3 := openBotApp()
	defer func() { _ = app3.Close(ctx) }()

	botRec, err := app3.Repos.Bots.Get(acmeCtx, testBotAtlas)
	if err != nil {
		t.Fatalf("app3.Repos.Bots.Get: %v", err)
	}
	if botRec.Version != 5 || botRec.Instructions != "Cloud resolved instructions v5" || botRec.ApprovalMode != "strict" {
		t.Fatalf("bot row did not durably persist across restart: %+v", botRec)
	}
	resolvedCard, err := conflict.BotConflictStoreFromApp(app3).GetCard(acmeCtx, "card-bot-sqlite-1")
	if err != nil || resolvedCard.Status != conflict.CardStatusResolved {
		t.Fatalf("expected resolved conflict card after restart, got card=%+v err=%v", resolvedCard, err)
	}
	mcpCfg, err := conflict.BotConfigStoreFromApp(app3).GetConfig(acmeCtx, conflict.ObjectTypeMCPServer, "mcp-github")
	if err != nil || mcpCfg.Version != 2 || mcpCfg.Text != "https://mcp.example.test" {
		t.Fatalf("expected durable non-bot config after restart, got cfg=%+v err=%v", mcpCfg, err)
	}
}

// Finding 2 (HIGH): WireCloud persists conflict cards and idempotency records
// in SQL so RoleHub and RoleAPI share state across replicas and restarts.
func TestBugbotR1_2_WireCloudSQLPersistenceAcrossHubAndAPI(t *testing.T) {
	fx := openSQLiteCloudFixture(t)
	ctx := context.Background()
	acmeCtx := ports.WithAccount(ctx, testAcctAcme)
	globexCtx := ports.WithAccount(ctx, testAcctGlobex)

	newCloudReplica := func(role cloudapp.Role, name string) *cloudapp.App {
		ca, err := cloudapp.New(
			ctx,
			cloudapp.Config{
				Role:        role,
				ServiceName: name,
				ListenAddr:  "127.0.0.1:0",
			},
			noExportCloudOpts(),
			cloudapp.WithRegistrations(
				func(a *cloudapp.App) {
					a.Clock = fx.clock
					a.Bus = fx.bus
					a.Commands = fx.queue
					a.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
					a.Repos.Register("core.store", fx.coreStore)
					a.Repos.Register("bots.store", fx.botStore)
					a.Repos.Register("devices.store", fx.devStore)
				},
				conflict.WireCloud,
			),
		)
		if err != nil {
			t.Fatalf("cloudapp.New(%s): %v", name, err)
		}
		t.Cleanup(func() { _ = ca.Close(context.Background()) })
		return ca
	}

	hubApp := newCloudReplica(cloudapp.RoleHub, "hugo-cloud-hub-r1-2")
	apiApp1 := newCloudReplica(cloudapp.RoleAPI, "hugo-cloud-api-r1-2a")

	// Detect conflict on RoleHub.
	detRes, err := conflict.DetectorFromApp(hubApp).Evaluate(acmeCtx, conflict.ConfigEvent{
		DeviceID:     testDeviceA,
		BotID:        testBotAtlas,
		ObjectType:   conflict.ObjectTypeBot,
		ObjectID:     testBotAtlas,
		Field:        "instructions",
		BaseVersion:  3,
		LocalVersion: 4,
		Text:         "Offline RoleHub draft v3",
		Seq:          41,
		At:           fx.clock.Now().UTC(),
	})
	if err != nil || detRes.Outcome != conflict.OutcomeConflict || detRes.Card == nil {
		t.Fatalf("RoleHub Evaluate: res=%+v err=%v", detRes, err)
	}
	cardID := detRes.Card.ID

	// RoleAPI replica #1 sees the open card created by RoleHub and enforces tenant isolation.
	if _, err := conflict.DetectorFromApp(apiApp1).GetCard(globexCtx, cardID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for cross-tenant card read, got %v", err)
	}
	cardsOnAPI, err := conflict.DetectorFromApp(apiApp1).ListCards(acmeCtx, conflict.CardFilter{Status: conflict.CardStatusOpen})
	if err != nil || len(cardsOnAPI) != 1 || cardsOnAPI[0].ID != cardID {
		t.Fatalf("RoleAPI did not see RoleHub conflict card: cards=%+v err=%v", cardsOnAPI, err)
	}

	// Resolve the conflict on RoleAPI replica #1 with Idempotency-Key.
	res1, err := conflict.ResolverFromApp(apiApp1).Resolve(acmeCtx, conflict.ResolveRequest{
		CardID:         cardID,
		Choice:         conflict.ChoiceMerged,
		MergedText:     "Merged across Hub+API v5",
		Actor:          testUserOwner,
		IdempotencyKey: "idem-multi-replica-r1-2",
	})
	if err != nil || res1.Version != 5 || res1.Replayed {
		t.Fatalf("RoleAPI resolve failed: res=%+v err=%v", res1, err)
	}
	if res1.Card.Resolution == nil || res1.Card.Resolution.CommandCSeqs[testDeviceA] <= 0 || res1.Card.Resolution.CommandCSeqs[testDeviceB] <= 0 {
		t.Fatalf("expected CommandCSeqs for both devices, got %+v", res1.Card.Resolution)
	}

	// RoleAPI replica #2 (fresh process/replica) sees persisted card + CommandCSeqs
	// and replays the Idempotency-Key cleanly from SQL without re-enqueuing commands.
	apiApp2 := newCloudReplica(cloudapp.RoleAPI, "hugo-cloud-api-r1-2b")
	cardOnReplica2, err := conflict.DetectorFromApp(apiApp2).GetCard(acmeCtx, cardID)
	if err != nil || cardOnReplica2.Status != conflict.CardStatusResolved {
		t.Fatalf("replica #2 get card: card=%+v err=%v", cardOnReplica2, err)
	}
	if cardOnReplica2.Resolution == nil ||
		cardOnReplica2.Resolution.CommandCSeqs[testDeviceA] != res1.Card.Resolution.CommandCSeqs[testDeviceA] ||
		cardOnReplica2.Resolution.CommandCSeqs[testDeviceB] != res1.Card.Resolution.CommandCSeqs[testDeviceB] {
		t.Fatalf("replica #2 missing persisted CommandCSeqs: %+v", cardOnReplica2.Resolution)
	}

	beforeA, _ := fx.queue.ListUnacked(acmeCtx, testDeviceA, 20)
	beforeB, _ := fx.queue.ListUnacked(acmeCtx, testDeviceB, 20)

	res2, err := conflict.ResolverFromApp(apiApp2).Resolve(acmeCtx, conflict.ResolveRequest{
		CardID:         cardID,
		Choice:         conflict.ChoiceMerged,
		MergedText:     "Merged across Hub+API v5",
		Actor:          testUserOwner,
		IdempotencyKey: "idem-multi-replica-r1-2",
	})
	if err != nil || !res2.Replayed || res2.Version != 5 {
		t.Fatalf("replica #2 idempotency replay failed: res=%+v err=%v", res2, err)
	}

	afterA, _ := fx.queue.ListUnacked(acmeCtx, testDeviceA, 20)
	afterB, _ := fx.queue.ListUnacked(acmeCtx, testDeviceB, 20)
	if len(afterA) != len(beforeA) || len(afterB) != len(beforeB) {
		t.Fatalf("idempotency replay on replica #2 enqueued duplicate commands: A %d->%d B %d->%d",
			len(beforeA), len(afterA), len(beforeB), len(afterB))
	}
}

// Finding 3 (HIGH): Single-connection SQLite (SetMaxOpenConns(1)) with a
// foreign a.Tx installed on cloudapp.App executes WireCloud Detector + Resolver
// with ZERO deadlock, and rolls back PutConfigIfVersion atomically when
// ResolveCardIfOpen fails inside the unified transaction.
func TestBugbotR1_3_WireCloudSingleConnSQLiteNoDeadlockAndAtomicTx(t *testing.T) {
	fx := openSQLiteCloudFixture(t)

	// Force single-connection SQLite pool — mismatched Tx contexts deadlock here immediately!
	fx.sqlDB.SetMaxOpenConns(1)
	fx.sqlDB.SetMaxIdleConns(1)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	acmeCtx := ports.WithAccount(ctx, testAcctAcme)

	// Wire cloudapp with a FOREIGN a.Tx (coreStore owns a DIFFERENT private tx
	// key than bots.Store, reproducing hugo-cloud's production wiring!).
	ca, err := cloudapp.New(
		ctx,
		cloudapp.Config{
			Role:        cloudapp.RoleAPI,
			ServiceName: "hugo-cloud-single-conn-r1-3",
			ListenAddr:  "127.0.0.1:0",
		},
		noExportCloudOpts(),
		cloudapp.WithRegistrations(
			func(a *cloudapp.App) {
				a.Clock = fx.clock
				a.Bus = fx.bus
				a.Tx = fx.coreStore // Foreign ports.Tx sharing the same single-conn *sql.DB!
				a.Commands = fx.queue
				a.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
				a.Repos.Register("core.store", fx.coreStore)
				a.Repos.Register("bots.store", fx.botStore)
				a.Repos.Register("devices.store", fx.devStore)
			},
			conflict.WireCloud,
		),
	)
	if err != nil {
		t.Fatalf("cloudapp.New: %v", err)
	}
	t.Cleanup(func() { _ = ca.Close(context.Background()) })

	// 1. Fast-forward apply + conflict detection + resolution must all complete
	// cleanly with ZERO deadlock on the 1-connection pool.
	det := conflict.DetectorFromApp(ca)
	res := conflict.ResolverFromApp(ca)

	ffRes, err := det.Evaluate(acmeCtx, conflict.ConfigEvent{
		DeviceID:     testDeviceA,
		BotID:        testBotAtlas,
		ObjectType:   conflict.ObjectTypeBot,
		ObjectID:     testBotAtlas,
		Field:        "instructions",
		BaseVersion:  4,
		LocalVersion: 5,
		Text:         "Fast-forward v5 on single-conn SQLite",
		Seq:          1,
		At:           fx.clock.Now().UTC(),
	})
	if err != nil || ffRes.Outcome != conflict.OutcomeApplied || ffRes.Version != 5 {
		t.Fatalf("fast-forward Evaluate on single-conn SQLite: res=%+v err=%v", ffRes, err)
	}

	confRes, err := det.Evaluate(acmeCtx, conflict.ConfigEvent{
		DeviceID:     testDeviceB,
		BotID:        testBotAtlas,
		ObjectType:   conflict.ObjectTypeBot,
		ObjectID:     testBotAtlas,
		Field:        "instructions",
		BaseVersion:  4,
		LocalVersion: 5,
		Text:         "Stale v4 edit from device B",
		Seq:          2,
		At:           fx.clock.Now().UTC(),
	})
	if err != nil || confRes.Outcome != conflict.OutcomeConflict || confRes.Card == nil {
		t.Fatalf("conflict Evaluate on single-conn SQLite: res=%+v err=%v", confRes, err)
	}

	resolved, err := res.Resolve(acmeCtx, conflict.ResolveRequest{
		CardID:         confRes.Card.ID,
		Choice:         conflict.ChoiceMine,
		Actor:          testUserOwner,
		IdempotencyKey: "idem-single-conn-1",
	})
	if err != nil || resolved.Version != 6 {
		t.Fatalf("Resolve on single-conn SQLite: res=%+v err=%v", resolved, err)
	}

	// 2. Prove unified SQLStore transaction atomicity: if ResolveCardIfOpen fails
	// after PutConfigIfVersion succeeds inside InTx, the bot config update MUST roll back!
	sqlStore, err := conflict.NewSQLStore(fx.coreStore.DB(), fx.clock)
	if err != nil {
		t.Fatalf("NewSQLStore: %v", err)
	}
	confRes2, err := det.Evaluate(acmeCtx, conflict.ConfigEvent{
		DeviceID:     testDeviceA,
		BotID:        testBotAtlas,
		ObjectType:   conflict.ObjectTypeBot,
		ObjectID:     testBotAtlas,
		Field:        "instructions",
		BaseVersion:  5,
		LocalVersion: 6,
		Text:         "Will trigger rollback test",
		Seq:          3,
		At:           fx.clock.Now().UTC(),
	})
	if err != nil || confRes2.Card == nil {
		t.Fatalf("second conflict Evaluate: res=%+v err=%v", confRes2, err)
	}

	sentinelErr := errors.New("simulated ResolveCardIfOpen failure")
	rollbackResolver, err := conflict.NewResolver(conflict.ResolverConfig{
		Configs:     sqlStore,
		Conflicts:   &failingResolveConflictStore{ConflictStore: sqlStore, failErr: sentinelErr},
		Commands:    fx.queue,
		Devices:     sqlStore,
		Idempotency: sqlStore,
		Tx:          sqlStore,
		Bus:         fx.bus,
		Clock:       fx.clock,
	})
	if err != nil {
		t.Fatalf("NewResolver(rollback): %v", err)
	}
	_, err = rollbackResolver.Resolve(acmeCtx, conflict.ResolveRequest{
		CardID: confRes2.Card.ID,
		Choice: conflict.ChoiceMine,
		Actor:  testUserOwner,
	})
	if !errors.Is(err, sentinelErr) {
		t.Fatalf("expected sentinel failure, got %v", err)
	}

	// Bot MUST still be at version 6 (PutConfigIfVersion rolled back cleanly!).
	botAfterRollback, err := fx.botStore.Bots().Get(acmeCtx, testBotAtlas)
	if err != nil {
		t.Fatalf("bot Get after rollback: %v", err)
	}
	if botAfterRollback.Version != 6 {
		t.Fatalf("expected bot version 6 after rolled-back resolve tx, got %d (split-commit bug!)", botAfterRollback.Version)
	}
}

// Finding 4 (HIGH): Transient cmds.Enqueue failure persists partial progress
// (CommandCSeqs), does not wedge Idempotency-Key retries, delivers remaining
// devices on retry without duplicating already-enqueued commands, persists
// final CommandCSeqs, emits config.changed once, and stores idempotency record.
func TestBugbotR1_4_ResolveEnqueueFailureRecoveryAndCommandCSeqsPersistence(t *testing.T) {
	fx := openSQLiteCloudFixture(t)
	ctx := context.Background()
	acmeCtx := ports.WithAccount(ctx, testAcctAcme)

	sqlStore, err := conflict.NewSQLStore(fx.coreStore.DB(), fx.clock)
	if err != nil {
		t.Fatalf("NewSQLStore: %v", err)
	}

	flaky := newFlakyCommands(fx.queue)
	det, err := conflict.NewDetector(conflict.DetectorConfig{
		Configs:   sqlStore,
		Conflicts: sqlStore,
		Commands:  fx.queue,
		Tx:        sqlStore,
		Bus:       fx.bus,
		Clock:     fx.clock,
	})
	if err != nil {
		t.Fatalf("NewDetector: %v", err)
	}

	resolver, err := conflict.NewResolver(conflict.ResolverConfig{
		Configs:     sqlStore,
		Conflicts:   sqlStore,
		Commands:    flaky,
		Devices:     sqlStore,
		Idempotency: sqlStore,
		Tx:          sqlStore,
		Bus:         fx.bus,
		Clock:       fx.clock,
	})
	if err != nil {
		t.Fatalf("NewResolver: %v", err)
	}

	detRes, err := det.Evaluate(acmeCtx, conflict.ConfigEvent{
		DeviceID:     testDeviceA,
		BotID:        testBotAtlas,
		ObjectType:   conflict.ObjectTypeBot,
		ObjectID:     testBotAtlas,
		Field:        "instructions",
		BaseVersion:  3,
		LocalVersion: 4,
		Text:         "Local draft for enqueue recovery",
		Seq:          10,
		At:           fx.clock.Now().UTC(),
	})
	if err != nil || detRes.Card == nil {
		t.Fatalf("Evaluate: res=%+v err=%v", detRes, err)
	}
	cardID := detRes.Card.ID

	// Subscribe to config.changed on ports.Bus to verify exact-once emission on recovery.
	var configChangedCount atomic.Int32
	subCtx, subCancel := context.WithCancel(ctx)
	defer subCancel()
	busSub, err := fx.bus.Subscribe(subCtx, conflict.AccountEventsTopic(testAcctAcme))
	if err != nil {
		t.Fatalf("bus.Subscribe: %v", err)
	}
	defer func() { _ = busSub.Unsubscribe() }()
	go func() {
		for msg := range busSub.Messages() {
			var env gen.EventEnvelope
			if json.Unmarshal(msg.Payload, &env) == nil && env.Type == string(gen.EventTypeConfigChanged) {
				configChangedCount.Add(1)
			}
		}
	}()

	// Fail Enqueue on testDeviceB while allowing testDeviceA to succeed.
	transientErr := errors.New("transient enqueue timeout on device B")
	flaky.SetError(testDeviceB, transientErr)

	req := conflict.ResolveRequest{
		CardID:         cardID,
		Choice:         conflict.ChoiceMine,
		Actor:          testUserOwner,
		IdempotencyKey: "idem-enqueue-recover-1",
	}
	if _, err := resolver.Resolve(acmeCtx, req); !errors.Is(err, transientErr) {
		t.Fatalf("expected transient enqueue error on attempt 1, got %v", err)
	}

	// Partial progress (device A's cseq) MUST be persisted on the card in SQL,
	// while config.changed must NOT have been published yet.
	midCard, err := sqlStore.GetCard(acmeCtx, cardID)
	if err != nil {
		t.Fatalf("GetCard mid-recovery: %v", err)
	}
	if midCard.Status != conflict.CardStatusResolved || midCard.Resolution == nil {
		t.Fatalf("expected resolved card with partial progress, got %+v", midCard)
	}
	if midCard.Resolution.CommandCSeqs[testDeviceA] <= 0 {
		t.Fatalf("expected device A cseq persisted after partial failure, got %+v", midCard.Resolution.CommandCSeqs)
	}
	if midCard.Resolution.CommandCSeqs[testDeviceB] != 0 {
		t.Fatalf("expected device B cseq 0 before recovery, got %+v", midCard.Resolution.CommandCSeqs)
	}
	if midCard.Resolution.EventPublished {
		t.Fatal("expected EventPublished=false before recovery")
	}

	// Retrying with the SAME key but a DIFFERENT choice MUST fail with ErrIdempotencyKeyReuse.
	mismatchReq := req
	mismatchReq.Choice = conflict.ChoiceTheirs
	if _, err := resolver.Resolve(acmeCtx, mismatchReq); !errors.Is(err, conflict.ErrIdempotencyKeyReuse) {
		t.Fatalf("expected ErrIdempotencyKeyReuse for mismatched payload during recovery, got %v", err)
	}

	// Retrying with a DIFFERENT Idempotency-Key MUST fail with ErrAlreadyResolved.
	otherKeyReq := req
	otherKeyReq.IdempotencyKey = "idem-different-key"
	if _, err := resolver.Resolve(acmeCtx, otherKeyReq); !errors.Is(err, conflict.ErrAlreadyResolved) {
		t.Fatalf("expected ErrAlreadyResolved for different key, got %v", err)
	}

	// Clear transient error and retry with the SAME Idempotency-Key and payload.
	flaky.SetError(testDeviceB, nil)
	recovered, err := resolver.Resolve(acmeCtx, req)
	if err != nil {
		t.Fatalf("recovery retry failed (wedged Idempotency-Key!): %v", err)
	}
	if recovered.Version != 5 {
		t.Fatalf("expected version 5, got %d", recovered.Version)
	}
	if flaky.Calls(testDeviceA) != 1 {
		t.Fatalf("device A must NOT be double-enqueued on retry; calls=%d", flaky.Calls(testDeviceA))
	}
	if flaky.Calls(testDeviceB) != 2 {
		t.Fatalf("expected device B called twice (1 failed + 1 succeeded), got %d", flaky.Calls(testDeviceB))
	}

	// Verify BOTH CommandCSeqs and EventPublished=true are durably persisted in SQL.
	persisted, err := sqlStore.GetCard(acmeCtx, cardID)
	if err != nil {
		t.Fatalf("GetCard post-recovery: %v", err)
	}
	if persisted.Resolution == nil ||
		persisted.Resolution.CommandCSeqs[testDeviceA] <= 0 ||
		persisted.Resolution.CommandCSeqs[testDeviceB] <= 0 ||
		!persisted.Resolution.EventPublished {
		t.Fatalf("expected complete persisted CommandCSeqs and EventPublished=true, got %+v", persisted.Resolution)
	}

	waitForCondition(t, 2*time.Second, "config.changed published once on recovery", func() bool {
		return configChangedCount.Load() == 1
	})

	// 3rd call with the same Idempotency-Key replays from the persisted idempotency store cleanly.
	replay, err := resolver.Resolve(acmeCtx, req)
	if err != nil || !replay.Replayed || replay.Version != 5 {
		t.Fatalf("expected clean idempotent replay on 3rd call, got res=%+v err=%v", replay, err)
	}
	if flaky.Calls(testDeviceA) != 1 || flaky.Calls(testDeviceB) != 2 {
		t.Fatalf("3rd replay unexpectedly invoked Enqueue: A=%d B=%d", flaky.Calls(testDeviceA), flaky.Calls(testDeviceB))
	}
	if configChangedCount.Load() != 1 {
		t.Fatalf("expected config.changed emitted exactly once, got %d", configChangedCount.Load())
	}
}

// Finding 5 (MEDIUM): BotRepoConfigStore, SQLStore, and SQLiteBotConfigStore
// preserve existing bot Instructions when obj.Text == "" during non-text
// updates, while still allowing explicit ClearText or snapshot instructions="".
func TestBugbotR1_5_PreserveBotInstructionsOnNonTextUpdate(t *testing.T) {
	ctx := context.Background()
	acmeCtx := ports.WithAccount(ctx, testAcctAcme)

	t.Run("BotRepoConfigStore_and_SQLStore", func(t *testing.T) {
		fx := openSQLiteCloudFixture(t)
		repoStore := conflict.NewBotRepoConfigStore(fx.botStore.Bots())
		sqlStore, err := conflict.NewSQLStore(fx.coreStore.DB(), fx.clock)
		if err != nil {
			t.Fatalf("NewSQLStore: %v", err)
		}

		// 1. PutConfigIfVersion via BotRepoConfigStore updating ONLY approval_mode (Text == "").
		err = repoStore.PutConfigIfVersion(acmeCtx, conflict.ConfigObject{
			ObjectType: conflict.ObjectTypeBot,
			ID:         testBotAtlas,
			Field:      "approval_mode",
			Version:    5,
			Text:       "",
			Snapshot:   json.RawMessage(`{"approval_mode":"strict"}`),
			UpdatedAt:  fx.clock.Now().UTC(),
		}, 4)
		if err != nil {
			t.Fatalf("BotRepoConfigStore.PutConfigIfVersion: %v", err)
		}
		bot5, err := fx.botStore.Bots().Get(acmeCtx, testBotAtlas)
		if err != nil {
			t.Fatalf("Bots.Get v5: %v", err)
		}
		if bot5.Version != 5 || bot5.ApprovalMode != "strict" || bot5.Instructions != "Cloud instructions v4 — authoritative cloud policy" {
			t.Fatalf("BotRepoConfigStore wiped Instructions on non-text update: %+v", bot5)
		}

		// 2. ApplyResolvedConfig via SQLStore updating ONLY placement (Text == "").
		applied, err := sqlStore.ApplyResolvedConfig(acmeCtx, conflict.ConfigObject{
			ObjectType: conflict.ObjectTypeBot,
			ID:         testBotAtlas,
			Field:      "placement",
			Version:    6,
			Text:       "",
			Snapshot:   json.RawMessage(`{"placement":"cloud"}`),
			UpdatedAt:  fx.clock.Now().UTC(),
		})
		if err != nil || !applied {
			t.Fatalf("SQLStore.ApplyResolvedConfig: applied=%v err=%v", applied, err)
		}
		bot6, err := fx.botStore.Bots().Get(acmeCtx, testBotAtlas)
		if err != nil {
			t.Fatalf("Bots.Get v6: %v", err)
		}
		if bot6.Version != 6 || bot6.Placement != "cloud" || bot6.Instructions != "Cloud instructions v4 — authoritative cloud policy" {
			t.Fatalf("SQLStore wiped Instructions on non-text update: %+v", bot6)
		}

		// 3. Explicit ClearText=true clears Instructions intentionally.
		err = sqlStore.PutConfigIfVersion(acmeCtx, conflict.ConfigObject{
			ObjectType: conflict.ObjectTypeBot,
			ID:         testBotAtlas,
			Field:      "instructions",
			Version:    7,
			Text:       "",
			ClearText:  true,
			UpdatedAt:  fx.clock.Now().UTC(),
		}, 6)
		if err != nil {
			t.Fatalf("SQLStore explicit ClearText: %v", err)
		}
		bot7, err := fx.botStore.Bots().Get(acmeCtx, testBotAtlas)
		if err != nil {
			t.Fatalf("Bots.Get v7: %v", err)
		}
		if bot7.Version != 7 || bot7.Instructions != "" {
			t.Fatalf("expected explicit ClearText to clear Instructions, got %+v", bot7)
		}
	})

	t.Run("SQLiteBotConfigStore", func(t *testing.T) {
		clk := newFixedClock(time.Date(2026, 12, 12, 19, 30, 0, 0, time.UTC))
		dir := t.TempDir()
		ba, err := botapp.New(ctx, botapp.Config{
			DataDir:          dir,
			SQLiteDSN:        filepath.Join(dir, "hugod_preserve.db"),
			InstallToken:     "test-token-r1-5",
			DisableTelemetry: true,
			Clock:            clk,
			Logger:           slog.New(slog.NewTextHandler(io.Discard, nil)),
		})
		if err != nil {
			t.Fatalf("botapp.New: %v", err)
		}
		defer func() { _ = ba.Close(ctx) }()

		if err := ba.Repos.Bots.Put(acmeCtx, botapp.BotRecord{
			ID:           testBotAtlas,
			AccountID:    testAcctAcme,
			Name:         "Atlas",
			Instructions: "Keep hugod instructions intact",
			ModelsJSON:   "{}",
			Placement:    "host",
			ApprovalMode: "balanced",
			MemoryOn:     true,
			Version:      4,
			CreatedAt:    clk.Now().UTC(),
		}); err != nil {
			t.Fatalf("seed bot: %v", err)
		}

		store := conflict.NewSQLiteBotConfigStore(ba.Repos.Bots, ba.Store.DB(), ba.Tx, clk)
		applied, err := store.ApplyResolvedConfig(acmeCtx, conflict.ConfigObject{
			ObjectType: conflict.ObjectTypeBot,
			ID:         testBotAtlas,
			Field:      "approval_mode",
			Version:    5,
			Text:       "",
			Snapshot:   json.RawMessage(`{"approval_mode":"strict"}`),
			UpdatedAt:  clk.Now().UTC(),
		})
		if err != nil || !applied {
			t.Fatalf("SQLiteBotConfigStore.ApplyResolvedConfig: applied=%v err=%v", applied, err)
		}
		got, err := ba.Repos.Bots.Get(acmeCtx, testBotAtlas)
		if err != nil {
			t.Fatalf("Bots.Get: %v", err)
		}
		if got.Version != 5 || got.ApprovalMode != "strict" || got.Instructions != "Keep hugod instructions intact" {
			t.Fatalf("SQLiteBotConfigStore wiped Instructions on non-text update: %+v", got)
		}
	})
}

// Finding 6 (MEDIUM): Detector.Evaluate is idempotent on replayed
// (device_id, seq) events — both after fast-forward apply (no spurious
// self-conflict) and after a transient cmds.Enqueue failure on conflict
// creation (retries enqueue without creating a duplicate conflict card).
func TestBugbotR1_6_DetectorEvaluateReplayIdempotencyAndEnqueueRetry(t *testing.T) {
	fx := openSQLiteCloudFixture(t)
	ctx := context.Background()
	acmeCtx := ports.WithAccount(ctx, testAcctAcme)

	sqlStore, err := conflict.NewSQLStore(fx.coreStore.DB(), fx.clock)
	if err != nil {
		t.Fatalf("NewSQLStore: %v", err)
	}
	flaky := newFlakyCommands(fx.queue)
	det, err := conflict.NewDetector(conflict.DetectorConfig{
		Configs:   sqlStore,
		Conflicts: sqlStore,
		Commands:  flaky,
		Tx:        sqlStore,
		Bus:       fx.bus,
		Clock:     fx.clock,
	})
	if err != nil {
		t.Fatalf("NewDetector: %v", err)
	}

	// Part A: Fast-forward apply followed by replay of the exact same (device_id, seq).
	ffEvt := conflict.ConfigEvent{
		DeviceID:     testDeviceA,
		BotID:        testBotAtlas,
		ObjectType:   conflict.ObjectTypeBot,
		ObjectID:     testBotAtlas,
		Field:        "instructions",
		BaseVersion:  4,
		LocalVersion: 5,
		Text:         "Clean fast-forward v5",
		Seq:          100,
		At:           fx.clock.Now().UTC(),
	}
	r1, err := det.Evaluate(acmeCtx, ffEvt)
	if err != nil || r1.Outcome != conflict.OutcomeApplied || r1.Version != 5 {
		t.Fatalf("initial fast-forward Evaluate: res=%+v err=%v", r1, err)
	}

	r2, err := det.Evaluate(acmeCtx, ffEvt)
	if err != nil || r2.Outcome != conflict.OutcomeDuplicate || r2.Version != 5 {
		t.Fatalf("replayed fast-forward Evaluate spuriously conflicted or failed: res=%+v err=%v", r2, err)
	}
	cards, err := det.ListCards(acmeCtx, conflict.CardFilter{})
	if err != nil || len(cards) != 0 {
		t.Fatalf("expected 0 conflict cards after replayed applied event, got %d (err=%v)", len(cards), err)
	}

	// Part B: Stale edit encounters transient cmds.Enqueue failure, then replays
	// the exact same (device_id, seq) once Enqueue recovers.
	transientErr := errors.New("transient command queue error")
	flaky.SetError(testDeviceA, transientErr)

	staleEvt := conflict.ConfigEvent{
		DeviceID:     testDeviceA,
		BotID:        testBotAtlas,
		ObjectType:   conflict.ObjectTypeBot,
		ObjectID:     testBotAtlas,
		Field:        "instructions",
		BaseVersion:  3,
		LocalVersion: 4,
		Text:         "Stale edit during transient enqueue outage",
		Seq:          101,
		At:           fx.clock.Now().UTC(),
	}
	if _, err := det.Evaluate(acmeCtx, staleEvt); !errors.Is(err, transientErr) {
		t.Fatalf("expected transient enqueue error on attempt 1, got %v", err)
	}

	// Card exists with CommandCSeq == 0.
	cardsAfterFail, err := det.ListCards(acmeCtx, conflict.CardFilter{Status: conflict.CardStatusOpen})
	if err != nil || len(cardsAfterFail) != 1 || cardsAfterFail[0].CommandCSeq != 0 {
		t.Fatalf("expected 1 persisted card with CommandCSeq=0, got %+v err=%v", cardsAfterFail, err)
	}
	origCardID := cardsAfterFail[0].ID

	// Clear transient failure and replay the exact same (device_id, seq).
	flaky.SetError(testDeviceA, nil)
	r3, err := det.Evaluate(acmeCtx, staleEvt)
	if err != nil || r3.Outcome != conflict.OutcomeConflict || r3.Card == nil {
		t.Fatalf("replayed conflict Evaluate failed to recover enqueue: res=%+v err=%v", r3, err)
	}
	if r3.Card.ID != origCardID || r3.Card.CommandCSeq <= 0 || r3.Command == nil {
		t.Fatalf("expected SAME card %s updated with positive CommandCSeq, got card=%+v cmd=%+v", origCardID, r3.Card, r3.Command)
	}

	cardsAfterRetry, err := det.ListCards(acmeCtx, conflict.CardFilter{})
	if err != nil || len(cardsAfterRetry) != 1 {
		t.Fatalf("expected still exactly 1 conflict card (no duplicate), got %d", len(cardsAfterRetry))
	}

	// Replaying a 3rd time returns OutcomeDuplicate with ZERO extra commands.
	r4, err := det.Evaluate(acmeCtx, staleEvt)
	if err != nil || r4.Outcome != conflict.OutcomeDuplicate || r4.Card == nil || r4.Card.ID != origCardID {
		t.Fatalf("expected OutcomeDuplicate on 3rd replay, got res=%+v err=%v", r4, err)
	}
	unacked, _ := fx.queue.ListUnacked(acmeCtx, testDeviceA, 10)
	if len(unacked) != 1 {
		t.Fatalf("expected exactly 1 config_conflict command enqueued, got %d", len(unacked))
	}
}

// Finding 7 (MEDIUM): collectTargetDevices validates explicit TargetDeviceIDs
// pre-commit (rejecting revoked, deleted, cross-tenant, or malformed IDs
// without mutating config/card), gracefully skips a revoked originating device,
// and tolerates concurrent ports.ErrNotFound during Enqueue so active devices
// still receive config.apply.
func TestBugbotR1_7_CollectTargetDevicesSkipsDeletedAndRejectsInvalid(t *testing.T) {
	fx := openSQLiteCloudFixture(t)
	ctx := context.Background()
	acmeCtx := ports.WithAccount(ctx, testAcctAcme)
	globexCtx := ports.WithAccount(ctx, testAcctGlobex)

	// Seed a foreign device in Globex to verify cross-tenant TargetDeviceID rejection.
	foreignDevID := "01J00000000000000000GLOBDV"
	if err := fx.devStore.Devices.Put(globexCtx, devices.Device{
		ID:        foreignDevID,
		AccountID: testAcctGlobex,
		Name:      "Globex Device",
		Kind:      "desktop",
		PublicKey: []byte("ed25519-pub-globex"),
		CreatedAt: fx.clock.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed globex device: %v", err)
	}

	sqlStore, err := conflict.NewSQLStore(fx.coreStore.DB(), fx.clock)
	if err != nil {
		t.Fatalf("NewSQLStore: %v", err)
	}
	det, err := conflict.NewDetector(conflict.DetectorConfig{
		Configs:   sqlStore,
		Conflicts: sqlStore,
		Commands:  fx.queue,
		Tx:        sqlStore,
		Bus:       fx.bus,
		Clock:     fx.clock,
	})
	if err != nil {
		t.Fatalf("NewDetector: %v", err)
	}

	detRes, err := det.Evaluate(acmeCtx, conflict.ConfigEvent{
		DeviceID:     testDeviceA,
		BotID:        testBotAtlas,
		ObjectType:   conflict.ObjectTypeBot,
		ObjectID:     testBotAtlas,
		Field:        "instructions",
		BaseVersion:  3,
		LocalVersion: 4,
		Text:         "Local edit from device A before revocation",
		Seq:          50,
		At:           fx.clock.Now().UTC(),
	})
	if err != nil || detRes.Card == nil {
		t.Fatalf("Evaluate: res=%+v err=%v", detRes, err)
	}
	cardID := detRes.Card.ID

	resolver, err := conflict.NewResolver(conflict.ResolverConfig{
		Configs:     sqlStore,
		Conflicts:   sqlStore,
		Commands:    fx.queue,
		Devices:     conflict.NewDeviceRepoLister(fx.devStore.Devices),
		Idempotency: sqlStore,
		Tx:          sqlStore,
		Bus:         fx.bus,
		Clock:       fx.clock,
	})
	if err != nil {
		t.Fatalf("NewResolver: %v", err)
	}

	// Revoke originating device A before resolution.
	revokedAt := fx.clock.Now().UTC()
	devA, err := fx.devStore.Devices.Get(acmeCtx, testDeviceA)
	if err != nil {
		t.Fatalf("Devices.Get(A): %v", err)
	}
	devA.RevokedAt = &revokedAt
	if err := fx.devStore.Devices.Put(acmeCtx, devA); err != nil {
		t.Fatalf("revoke device A: %v", err)
	}

	// 1. Explicit malformed, nonexistent, revoked, and foreign TargetDeviceIDs
	// MUST fail pre-commit without modifying card or bot version.
	for _, tc := range []struct {
		name    string
		targets []string
		wantErr error
	}{
		{name: "malformed_whitespace", targets: []string{"bad device id"}, wantErr: ports.ErrInvalidInput},
		{name: "nonexistent", targets: []string{"01J0000000000000000000NOPE"}, wantErr: ports.ErrNotFound},
		{name: "revoked", targets: []string{testDeviceA}, wantErr: ports.ErrNotFound},
		{name: "cross_tenant", targets: []string{foreignDevID}, wantErr: ports.ErrNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, rErr := resolver.Resolve(acmeCtx, conflict.ResolveRequest{
				CardID:          cardID,
				Choice:          conflict.ChoiceMine,
				Actor:           testUserOwner,
				TargetDeviceIDs: tc.targets,
			})
			if !errors.Is(rErr, tc.wantErr) {
				t.Fatalf("Resolve(%s): want %v, got %v", tc.name, tc.wantErr, rErr)
			}
			// Verify pre-commit: card remains open and bot remains version 4.
			c, _ := sqlStore.GetCard(acmeCtx, cardID)
			b, _ := fx.botStore.Bots().Get(acmeCtx, testBotAtlas)
			if c.Status != conflict.CardStatusOpen || b.Version != 4 {
				t.Fatalf("Resolve(%s) mutated state before validation: card=%s bot_ver=%d", tc.name, c.Status, b.Version)
			}
		})
	}

	// 2. Resolving without explicit TargetDeviceIDs gracefully skips revoked
	// originating testDeviceA and delivers config.apply to active testDeviceB.
	resolved, err := resolver.Resolve(acmeCtx, conflict.ResolveRequest{
		CardID:         cardID,
		Choice:         conflict.ChoiceMine,
		Actor:          testUserOwner,
		IdempotencyKey: "idem-skip-revoked-origin",
	})
	if err != nil || resolved.Version != 5 {
		t.Fatalf("Resolve with revoked origin device failed: res=%+v err=%v", resolved, err)
	}
	if _, sentToRevoked := resolved.Card.Resolution.CommandCSeqs[testDeviceA]; sentToRevoked {
		t.Fatalf("expected revoked origin device A skipped, got CommandCSeqs=%+v", resolved.Card.Resolution.CommandCSeqs)
	}
	if resolved.Card.Resolution.CommandCSeqs[testDeviceB] <= 0 {
		t.Fatalf("expected active device B to receive config.apply, got CommandCSeqs=%+v", resolved.Card.Resolution.CommandCSeqs)
	}

	// 3. Defense-in-depth: concurrent ports.ErrNotFound during cmds.Enqueue for
	// one device records it in SkippedDevices while still delivering to active devices.
	devC := "01J0000000000000000000DEVC"
	if err := fx.devStore.Devices.Put(acmeCtx, devices.Device{
		ID:        devC,
		AccountID: testAcctAcme,
		Name:      "Device C",
		Kind:      "desktop",
		PublicKey: []byte("ed25519-pub-devC"),
		CreatedAt: fx.clock.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed device C: %v", err)
	}
	detRes2, err := det.Evaluate(acmeCtx, conflict.ConfigEvent{
		DeviceID:     testDeviceB,
		BotID:        testBotAtlas,
		ObjectType:   conflict.ObjectTypeBot,
		ObjectID:     testBotAtlas,
		Field:        "instructions",
		BaseVersion:  4,
		LocalVersion: 5,
		Text:         "Second conflict for concurrent ErrNotFound test",
		Seq:          51,
		At:           fx.clock.Now().UTC(),
	})
	if err != nil || detRes2.Card == nil {
		t.Fatalf("Evaluate #2: res=%+v err=%v", detRes2, err)
	}

	flaky := newFlakyCommands(fx.queue)
	flaky.SetError(testDeviceB, ports.ErrNotFound) // Simulate device B deleted concurrently after pre-check.
	concurrentResolver, err := conflict.NewResolver(conflict.ResolverConfig{
		Configs:     sqlStore,
		Conflicts:   sqlStore,
		Commands:    flaky,
		Devices:     conflict.NewDeviceRepoLister(fx.devStore.Devices),
		Idempotency: sqlStore,
		Tx:          sqlStore,
		Bus:         fx.bus,
		Clock:       fx.clock,
	})
	if err != nil {
		t.Fatalf("NewResolver(concurrent): %v", err)
	}

	res2, err := concurrentResolver.Resolve(acmeCtx, conflict.ResolveRequest{
		CardID:         detRes2.Card.ID,
		Choice:         conflict.ChoiceTheirs,
		Actor:          testUserOwner,
		IdempotencyKey: "idem-concurrent-notfound",
	})
	if err != nil || res2.Version != 6 {
		t.Fatalf("Resolve failed on concurrent ErrNotFound instead of skipping gone device: res=%+v err=%v", res2, err)
	}
	if res2.Card.Resolution.CommandCSeqs[devC] <= 0 {
		t.Fatalf("expected active device C to receive config.apply, got %+v", res2.Card.Resolution.CommandCSeqs)
	}
	foundSkipped := false
	for _, s := range res2.Card.Resolution.SkippedDevices {
		if s == testDeviceB {
			foundSkipped = true
		}
	}
	if !foundSkipped {
		t.Fatalf("expected concurrently deleted device B in SkippedDevices, got %+v", res2.Card.Resolution.SkippedDevices)
	}
}

// Finding 8 (MEDIUM): WireCloud registers the RoleHub RunBusSubscriber runner
// unconditionally even when a.Bus == nil during registration, resolving a.Bus
// lazily at runtime when Serve starts.
func TestBugbotR1_8_WireCloudRegistersRoleHubRunnerWhenBusSetLate(t *testing.T) {
	fx := openSQLiteCloudFixture(t)
	ctx := context.Background()
	acmeCtx := ports.WithAccount(ctx, testAcctAcme)

	// Register conflict.WireCloud WHILE a.Bus is STILL nil, then assign a.Bus
	// in a later registrar (simulating hugo-cloud's real registration order!).
	ca, err := cloudapp.New(
		ctx,
		cloudapp.Config{
			Role:        cloudapp.RoleHub,
			ServiceName: "hugo-cloud-hub-late-bus-r1-8",
			ListenAddr:  "127.0.0.1:0",
		},
		noExportCloudOpts(),
		cloudapp.WithRegistrations(
			func(a *cloudapp.App) {
				a.Clock = fx.clock
				a.Bus = nil // Explicitly nil when WireCloud executes!
				a.Commands = fx.queue
				a.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
				a.Repos.Register("core.store", fx.coreStore)
				a.Repos.Register("bots.store", fx.botStore)
				a.Repos.Register("devices.store", fx.devStore)
			},
			conflict.WireCloud,
			func(a *cloudapp.App) {
				a.Bus = fx.bus // Populated AFTER WireCloud!
			},
		),
	)
	if err != nil {
		t.Fatalf("cloudapp.New: %v", err)
	}
	t.Cleanup(func() { _ = ca.Close(context.Background()) })

	serveCtx, cancelServe := context.WithCancel(ctx)
	serveDone := make(chan error, 1)
	go func() {
		serveDone <- ca.Serve(serveCtx)
	}()

	// Wait briefly for RoleHub runner to subscribe on fx.bus.
	time.Sleep(50 * time.Millisecond)

	// Publish a stale config.changed event onto fx.bus; the lazily-resolved
	// RoleHub runner MUST receive it and persist a conflict card.
	rawData, _ := json.Marshal(map[string]any{
		"object_type":  "bot",
		"id":           testBotAtlas,
		"version":      4,
		"base_version": 3,
		"operation":    "update",
		"instructions": "Late-wired bus stale edit",
	})
	envBytes, _ := json.Marshal(gen.EventEnvelope{
		Type:      string(gen.EventTypeConfigChanged),
		AccountID: testAcctAcme,
		DeviceID:  testDeviceA,
		Seq:       77,
		Fence:     1,
		At:        fx.clock.Now().UTC(),
		BotID:     testBotAtlas,
		Data:      rawData,
	})
	if err := fx.bus.Publish(acmeCtx, string(gen.EventTypeConfigChanged), envBytes); err != nil {
		t.Fatalf("bus.Publish: %v", err)
	}

	waitForCondition(t, 2*time.Second, "RoleHub runner wired with late a.Bus creates conflict card", func() bool {
		cards, lErr := conflict.DetectorFromApp(ca).ListCards(acmeCtx, conflict.CardFilter{Status: conflict.CardStatusOpen})
		return lErr == nil && len(cards) == 1 && cards[0].SourceSeq == 77
	})

	cancelServe()
	if err := <-serveDone; err != nil {
		t.Fatalf("ca.Serve shutdown returned error: %v", err)
	}

	// Also verify RunBusSubscriber exits cleanly (no-op, no panic) when a.Bus stays nil.
	caNoBus, err := cloudapp.New(
		ctx,
		cloudapp.Config{
			Role:        cloudapp.RoleHub,
			ServiceName: "hugo-cloud-hub-no-bus-r1-8",
			ListenAddr:  "127.0.0.1:0",
		},
		noExportCloudOpts(),
		cloudapp.WithRegistrations(conflict.WireCloud),
	)
	if err != nil {
		t.Fatalf("cloudapp.New(no bus): %v", err)
	}
	t.Cleanup(func() { _ = caNoBus.Close(context.Background()) })
	if err := conflict.DetectorFromApp(caNoBus).RunBusSubscriber(ctx); err != nil {
		t.Fatalf("expected clean nil return when Bus is nil at runtime, got %v", err)
	}
}

// --- Round 2 Bugbot regression tests (3 findings) ---

// Finding 1 (HIGH): Empty-text conflict resolutions (`ChoiceMine`,
// `ChoiceTheirs`, and `ChoiceMerged` with explicit clear or empty pointer)
// persist ClearText=true on ConflictCard, Resolution, and
// ConfigApplyCommandPayload so Instructions/text is cleared both in cloud
// storage and on paired devices receiving `config.apply`.
func TestBugbotR2_1_EmptyTextConflictResolutionsClearConfig(t *testing.T) {
	ctx := context.Background()
	acmeCtx := ports.WithAccount(ctx, testAcctAcme)

	openBotWithSeed := func(t *testing.T, clk ports.Clock, initialInstructions string) (*botapp.App, ports.CommandApplier) {
		t.Helper()
		dir := t.TempDir()
		ba, err := botapp.New(ctx, botapp.Config{
			DataDir:          dir,
			SQLiteDSN:        filepath.Join(dir, "hugod_r2_1.db"),
			InstallToken:     "test-token-r2-1",
			DisableTelemetry: true,
			Clock:            clk,
			Logger:           slog.New(slog.NewTextHandler(io.Discard, nil)),
			Registrars:       []func(*botapp.App) error{commands.WireBot, conflict.WireBot},
		})
		if err != nil {
			t.Fatalf("botapp.New: %v", err)
		}
		t.Cleanup(func() { _ = ba.Close(ctx) })
		if err := ba.Repos.Bots.Put(acmeCtx, botapp.BotRecord{
			ID:           testBotAtlas,
			AccountID:    testAcctAcme,
			Name:         "Atlas",
			Instructions: initialInstructions,
			ModelsJSON:   "{}",
			Placement:    "host",
			ApprovalMode: "balanced",
			MemoryOn:     true,
			Version:      4,
			CreatedAt:    clk.Now().UTC(),
		}); err != nil {
			t.Fatalf("seed hugod bot: %v", err)
		}
		reg := commands.RegistryFromApp(ba)
		applier, ok := reg.Lookup(conflict.CommandTypeConfigApply)
		if !ok {
			t.Fatal("missing config.apply applier")
		}
		return ba, applier
	}

	t.Run("ChoiceMine_clears_instructions_on_cloud_and_devices", func(t *testing.T) {
		fx := openSQLiteCloudFixture(t)
		sqlStore, err := conflict.NewSQLStore(fx.coreStore.DB(), fx.clock)
		if err != nil {
			t.Fatalf("NewSQLStore: %v", err)
		}
		det, err := conflict.NewDetector(conflict.DetectorConfig{
			Configs: sqlStore, Conflicts: sqlStore, Commands: fx.queue, Tx: sqlStore, Bus: fx.bus, Clock: fx.clock,
		})
		if err != nil {
			t.Fatalf("NewDetector: %v", err)
		}
		res, err := conflict.NewResolver(conflict.ResolverConfig{
			Configs: sqlStore, Conflicts: sqlStore, Commands: fx.queue, Devices: sqlStore, Idempotency: sqlStore, Tx: sqlStore, Bus: fx.bus, Clock: fx.clock,
		})
		if err != nil {
			t.Fatalf("NewResolver: %v", err)
		}

		// Offline device explicitly cleared instructions while cloud holds non-empty v4.
		evRes, err := det.Evaluate(acmeCtx, conflict.ConfigEvent{
			DeviceID:     testDeviceA,
			BotID:        testBotAtlas,
			ObjectType:   conflict.ObjectTypeBot,
			ObjectID:     testBotAtlas,
			Field:        "instructions",
			BaseVersion:  3,
			LocalVersion: 4,
			Text:         "",
			ClearText:    true,
			Seq:          201,
			At:           fx.clock.Now().UTC(),
		})
		if err != nil || evRes.Card == nil {
			t.Fatalf("Evaluate: res=%+v err=%v", evRes, err)
		}
		// Verify LocalClearText persisted in SQL.
		persistedCard, err := sqlStore.GetCard(acmeCtx, evRes.Card.ID)
		if err != nil || !persistedCard.LocalClearText || persistedCard.CloudClearText {
			t.Fatalf("expected LocalClearText=true CloudClearText=false in SQL, got %+v err=%v", persistedCard, err)
		}

		resolved, err := res.Resolve(acmeCtx, conflict.ResolveRequest{
			CardID:         evRes.Card.ID,
			Choice:         conflict.ChoiceMine,
			Actor:          testUserOwner,
			IdempotencyKey: "idem-r2-1-mine-clear",
		})
		if err != nil || resolved.Version != 5 {
			t.Fatalf("Resolve(ChoiceMine): res=%+v err=%v", resolved, err)
		}
		if resolved.Card.Resolution == nil || !resolved.Card.Resolution.ClearText {
			t.Fatalf("expected Resolution.ClearText=true, got %+v", resolved.Card.Resolution)
		}
		cloudBot, err := fx.botStore.Bots().Get(acmeCtx, testBotAtlas)
		if err != nil || cloudBot.Version != 5 || cloudBot.Instructions != "" {
			t.Fatalf("expected cloud Instructions cleared to \"\" at v5, got %+v err=%v", cloudBot, err)
		}

		// Deliver the emitted config.apply command to a real SQLite-backed hugod device
		// that still had non-empty Instructions at v4.
		ba, applyApplier := openBotWithSeed(t, fx.clock, "Stale non-empty local instructions v4")
		unackedB, err := fx.queue.ListUnacked(acmeCtx, testDeviceB, 10)
		if err != nil || len(unackedB) != 1 || unackedB[0].Type != conflict.CommandTypeConfigApply {
			t.Fatalf("expected 1 config.apply command for device B, got %+v err=%v", unackedB, err)
		}
		applyRes, err := applyApplier(acmeCtx, unackedB[0])
		if err != nil || applyRes.Rejected {
			t.Fatalf("apply config.apply on hugod: res=%+v err=%v", applyRes, err)
		}
		localBot, err := ba.Repos.Bots.Get(acmeCtx, testBotAtlas)
		if err != nil || localBot.Version != 5 || localBot.Instructions != "" {
			t.Fatalf("expected hugod Instructions cleared to \"\" at v5, got %+v err=%v", localBot, err)
		}
	})

	t.Run("ChoiceTheirs_clears_instructions_on_cloud_and_devices", func(t *testing.T) {
		fx := openSQLiteCloudFixture(t)
		sqlStore, err := conflict.NewSQLStore(fx.coreStore.DB(), fx.clock)
		if err != nil {
			t.Fatalf("NewSQLStore: %v", err)
		}
		// Advance cloud bot to empty Instructions at v4.
		cloudBot, err := fx.botStore.Bots().Get(acmeCtx, testBotAtlas)
		if err != nil {
			t.Fatalf("Bots.Get: %v", err)
		}
		cloudBot.Instructions = ""
		if err := fx.botStore.Bots().Put(acmeCtx, cloudBot); err != nil {
			t.Fatalf("Bots.Put empty cloud instructions: %v", err)
		}

		det, err := conflict.NewDetector(conflict.DetectorConfig{
			Configs: sqlStore, Conflicts: sqlStore, Commands: fx.queue, Tx: sqlStore, Bus: fx.bus, Clock: fx.clock,
		})
		if err != nil {
			t.Fatalf("NewDetector: %v", err)
		}
		res, err := conflict.NewResolver(conflict.ResolverConfig{
			Configs: sqlStore, Conflicts: sqlStore, Commands: fx.queue, Devices: sqlStore, Idempotency: sqlStore, Tx: sqlStore, Bus: fx.bus, Clock: fx.clock,
		})
		if err != nil {
			t.Fatalf("NewResolver: %v", err)
		}

		// Offline device has non-empty instructions while cloud has "".
		evRes, err := det.Evaluate(acmeCtx, conflict.ConfigEvent{
			DeviceID:     testDeviceA,
			BotID:        testBotAtlas,
			ObjectType:   conflict.ObjectTypeBot,
			ObjectID:     testBotAtlas,
			Field:        "instructions",
			BaseVersion:  3,
			LocalVersion: 4,
			Text:         "Offline non-empty draft on device A",
			Seq:          202,
			At:           fx.clock.Now().UTC(),
		})
		if err != nil || evRes.Card == nil {
			t.Fatalf("Evaluate: res=%+v err=%v", evRes, err)
		}
		persistedCard, err := sqlStore.GetCard(acmeCtx, evRes.Card.ID)
		if err != nil || !persistedCard.CloudClearText || persistedCard.LocalClearText {
			t.Fatalf("expected CloudClearText=true LocalClearText=false in SQL, got %+v err=%v", persistedCard, err)
		}

		resolved, err := res.Resolve(acmeCtx, conflict.ResolveRequest{
			CardID:         evRes.Card.ID,
			Choice:         conflict.ChoiceTheirs,
			Actor:          testUserOwner,
			IdempotencyKey: "idem-r2-1-theirs-clear",
		})
		if err != nil || resolved.Version != 5 {
			t.Fatalf("Resolve(ChoiceTheirs): res=%+v err=%v", resolved, err)
		}
		if resolved.Card.Resolution == nil || !resolved.Card.Resolution.ClearText {
			t.Fatalf("expected Resolution.ClearText=true, got %+v", resolved.Card.Resolution)
		}

		// Device A had non-empty offline draft; config.apply MUST clear it back to "".
		ba, applyApplier := openBotWithSeed(t, fx.clock, "Offline non-empty draft on device A")
		unackedB, err := fx.queue.ListUnacked(acmeCtx, testDeviceB, 10)
		if err != nil || len(unackedB) != 1 {
			t.Fatalf("expected 1 config.apply command for device B, got %+v err=%v", unackedB, err)
		}
		if applyRes, err := applyApplier(acmeCtx, unackedB[0]); err != nil || applyRes.Rejected {
			t.Fatalf("apply config.apply on hugod: res=%+v err=%v", applyRes, err)
		}
		localBot, err := ba.Repos.Bots.Get(acmeCtx, testBotAtlas)
		if err != nil || localBot.Version != 5 || localBot.Instructions != "" {
			t.Fatalf("expected hugod Instructions cleared to \"\" via ChoiceTheirs, got %+v err=%v", localBot, err)
		}
	})

	t.Run("ChoiceMerged_empty_ptr_and_clear_text_clear_instructions", func(t *testing.T) {
		fx := openSQLiteCloudFixture(t)
		sqlStore, err := conflict.NewSQLStore(fx.coreStore.DB(), fx.clock)
		if err != nil {
			t.Fatalf("NewSQLStore: %v", err)
		}
		det, err := conflict.NewDetector(conflict.DetectorConfig{
			Configs: sqlStore, Conflicts: sqlStore, Commands: fx.queue, Tx: sqlStore, Bus: fx.bus, Clock: fx.clock,
		})
		if err != nil {
			t.Fatalf("NewDetector: %v", err)
		}
		res, err := conflict.NewResolver(conflict.ResolverConfig{
			Configs: sqlStore, Conflicts: sqlStore, Commands: fx.queue, Devices: sqlStore, Idempotency: sqlStore, Tx: sqlStore, Bus: fx.bus, Clock: fx.clock,
		})
		if err != nil {
			t.Fatalf("NewResolver: %v", err)
		}

		evRes, err := det.Evaluate(acmeCtx, conflict.ConfigEvent{
			DeviceID:     testDeviceA,
			BotID:        testBotAtlas,
			ObjectType:   conflict.ObjectTypeBot,
			ObjectID:     testBotAtlas,
			Field:        "instructions",
			BaseVersion:  3,
			LocalVersion: 4,
			Text:         "Offline text v3",
			Seq:          203,
			At:           fx.clock.Now().UTC(),
		})
		if err != nil || evRes.Card == nil {
			t.Fatalf("Evaluate: res=%+v err=%v", evRes, err)
		}

		// MergedTextPtr pointing to "" explicitly clears non-empty cloud + device instructions.
		emptyStr := ""
		resolved, err := res.Resolve(acmeCtx, conflict.ResolveRequest{
			CardID:         evRes.Card.ID,
			Choice:         conflict.ChoiceMerged,
			MergedTextPtr:  &emptyStr,
			Actor:          testUserOwner,
			IdempotencyKey: "idem-r2-1-merged-clear",
		})
		if err != nil || resolved.Version != 5 {
			t.Fatalf("Resolve(ChoiceMerged, empty ptr): res=%+v err=%v", resolved, err)
		}
		if resolved.Card.Resolution == nil || !resolved.Card.Resolution.ClearText {
			t.Fatalf("expected Resolution.ClearText=true for MergedTextPtr=\"\", got %+v", resolved.Card.Resolution)
		}
		cloudBot, err := fx.botStore.Bots().Get(acmeCtx, testBotAtlas)
		if err != nil || cloudBot.Version != 5 || cloudBot.Instructions != "" {
			t.Fatalf("expected cloud Instructions cleared to \"\" via ChoiceMerged, got %+v err=%v", cloudBot, err)
		}

		ba, applyApplier := openBotWithSeed(t, fx.clock, "Local instructions v4")
		unackedB, err := fx.queue.ListUnacked(acmeCtx, testDeviceB, 10)
		if err != nil || len(unackedB) != 1 {
			t.Fatalf("expected 1 config.apply command for device B, got %+v err=%v", unackedB, err)
		}
		if applyRes, err := applyApplier(acmeCtx, unackedB[0]); err != nil || applyRes.Rejected {
			t.Fatalf("apply config.apply on hugod: res=%+v err=%v", applyRes, err)
		}
		localBot, err := ba.Repos.Bots.Get(acmeCtx, testBotAtlas)
		if err != nil || localBot.Version != 5 || localBot.Instructions != "" {
			t.Fatalf("expected hugod Instructions cleared to \"\" via ChoiceMerged, got %+v err=%v", localBot, err)
		}
	})

	t.Run("ChoiceMine_non_text_snapshot_still_preserves_instructions", func(t *testing.T) {
		fx := openSQLiteCloudFixture(t)
		sqlStore, err := conflict.NewSQLStore(fx.coreStore.DB(), fx.clock)
		if err != nil {
			t.Fatalf("NewSQLStore: %v", err)
		}
		det, err := conflict.NewDetector(conflict.DetectorConfig{
			Configs: sqlStore, Conflicts: sqlStore, Commands: fx.queue, Tx: sqlStore, Bus: fx.bus, Clock: fx.clock,
		})
		if err != nil {
			t.Fatalf("NewDetector: %v", err)
		}
		res, err := conflict.NewResolver(conflict.ResolverConfig{
			Configs: sqlStore, Conflicts: sqlStore, Commands: fx.queue, Devices: sqlStore, Idempotency: sqlStore, Tx: sqlStore, Bus: fx.bus, Clock: fx.clock,
		})
		if err != nil {
			t.Fatalf("NewResolver: %v", err)
		}

		evRes, err := det.Evaluate(acmeCtx, conflict.ConfigEvent{
			DeviceID:     testDeviceA,
			BotID:        testBotAtlas,
			ObjectType:   conflict.ObjectTypeBot,
			ObjectID:     testBotAtlas,
			Field:        "approval_mode",
			BaseVersion:  3,
			LocalVersion: 4,
			Text:         "",
			ClearText:    false,
			Snapshot:     json.RawMessage(`{"approval_mode":"strict"}`),
			Seq:          204,
			At:           fx.clock.Now().UTC(),
		})
		if err != nil || evRes.Card == nil {
			t.Fatalf("Evaluate: res=%+v err=%v", evRes, err)
		}
		if evRes.Card.LocalClearText {
			t.Fatalf("expected LocalClearText=false for non-text approval_mode snapshot, got %+v", evRes.Card)
		}
		resolved, err := res.Resolve(acmeCtx, conflict.ResolveRequest{
			CardID: evRes.Card.ID,
			Choice: conflict.ChoiceMine,
			Actor:  testUserOwner,
		})
		if err != nil || resolved.Version != 5 {
			t.Fatalf("Resolve(ChoiceMine non-text): res=%+v err=%v", resolved, err)
		}
		cloudBot, err := fx.botStore.Bots().Get(acmeCtx, testBotAtlas)
		if err != nil || cloudBot.ApprovalMode != "strict" || cloudBot.Instructions != "Cloud instructions v4 — authoritative cloud policy" {
			t.Fatalf("expected ApprovalMode=strict and Instructions preserved, got %+v err=%v", cloudBot, err)
		}
	})
}

// Finding 2 (HIGH): Multiple independent RoleHub replicas (separate Detector
// and SQLStore instances with no shared process-local mutex) concurrently
// evaluating the identical `(device_id, seq)` fast-forward or conflict event
// against shared SQL NEVER raise false conflicts or create duplicate cards or
// duplicate `config_conflict` commands.
func TestBugbotR2_2_MultiReplicaRoleHubConcurrentEvaluateNoFalseConflictOrDuplicates(t *testing.T) {
	ctx := context.Background()
	acmeCtx := ports.WithAccount(ctx, testAcctAcme)

	const numReplicas = 6

	t.Run("concurrent_fast_forward_same_device_seq", func(t *testing.T) {
		fx := openSQLiteCloudFixture(t)
		detectors := make([]*conflict.Detector, numReplicas)
		for i := range numReplicas {
			store, err := conflict.NewSQLStore(fx.coreStore.DB(), fx.clock)
			if err != nil {
				t.Fatalf("NewSQLStore replica %d: %v", i, err)
			}
			det, err := conflict.NewDetector(conflict.DetectorConfig{
				Configs:   store,
				Conflicts: store,
				Commands:  fx.queue,
				Tx:        store,
				Bus:       fx.bus,
				Clock:     fx.clock,
			})
			if err != nil {
				t.Fatalf("NewDetector replica %d: %v", i, err)
			}
			detectors[i] = det
		}

		ev := conflict.ConfigEvent{
			DeviceID:     testDeviceA,
			BotID:        testBotAtlas,
			ObjectType:   conflict.ObjectTypeBot,
			ObjectID:     testBotAtlas,
			Field:        "instructions",
			BaseVersion:  4,
			LocalVersion: 5,
			Text:         "Multi-replica fast-forward v5",
			Seq:          501,
			At:           fx.clock.Now().UTC(),
		}

		start := make(chan struct{})
		results := make([]conflict.EvalResult, numReplicas)
		errs := make([]error, numReplicas)
		var wg sync.WaitGroup
		for i := range numReplicas {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start
				results[idx], errs[idx] = detectors[idx].Evaluate(acmeCtx, ev)
			}(i)
		}
		close(start)
		wg.Wait()

		var applied, dupes, conflicts int
		for i := range numReplicas {
			if errs[i] != nil {
				t.Fatalf("replica %d Evaluate error: %v", i, errs[i])
			}
			switch results[i].Outcome {
			case conflict.OutcomeApplied:
				applied++
			case conflict.OutcomeDuplicate:
				dupes++
			case conflict.OutcomeConflict:
				conflicts++
			}
			if results[i].Version != 5 {
				t.Fatalf("replica %d expected Version=5, got %+v", i, results[i])
			}
		}
		if applied != 1 || dupes != numReplicas-1 || conflicts != 0 {
			t.Fatalf("expected 1 applied, %d duplicates, 0 false conflicts; got applied=%d dupes=%d conflicts=%d",
				numReplicas-1, applied, dupes, conflicts)
		}

		cards, err := detectors[0].ListCards(acmeCtx, conflict.CardFilter{})
		if err != nil || len(cards) != 0 {
			t.Fatalf("expected 0 conflict cards on concurrent fast-forward, got %d err=%v", len(cards), err)
		}
		unacked, err := fx.queue.ListUnacked(acmeCtx, testDeviceA, 20)
		if err != nil || len(unacked) != 0 {
			t.Fatalf("expected 0 config_conflict commands on concurrent fast-forward, got %d err=%v", len(unacked), err)
		}
		cloudBot, err := fx.botStore.Bots().Get(acmeCtx, testBotAtlas)
		if err != nil || cloudBot.Version != 5 || cloudBot.Instructions != "Multi-replica fast-forward v5" {
			t.Fatalf("unexpected bot state after concurrent fast-forward: %+v err=%v", cloudBot, err)
		}
	})

	t.Run("concurrent_conflict_same_device_seq", func(t *testing.T) {
		fx := openSQLiteCloudFixture(t)
		detectors := make([]*conflict.Detector, numReplicas)
		for i := range numReplicas {
			store, err := conflict.NewSQLStore(fx.coreStore.DB(), fx.clock)
			if err != nil {
				t.Fatalf("NewSQLStore replica %d: %v", i, err)
			}
			det, err := conflict.NewDetector(conflict.DetectorConfig{
				Configs:   store,
				Conflicts: store,
				Commands:  fx.queue,
				Tx:        store,
				Bus:       fx.bus,
				Clock:     fx.clock,
			})
			if err != nil {
				t.Fatalf("NewDetector replica %d: %v", i, err)
			}
			detectors[i] = det
		}

		ev := conflict.ConfigEvent{
			DeviceID:     testDeviceA,
			BotID:        testBotAtlas,
			ObjectType:   conflict.ObjectTypeBot,
			ObjectID:     testBotAtlas,
			Field:        "instructions",
			BaseVersion:  3,
			LocalVersion: 4,
			Text:         "Multi-replica stale v3 edit",
			Seq:          502,
			At:           fx.clock.Now().UTC(),
		}

		start := make(chan struct{})
		results := make([]conflict.EvalResult, numReplicas)
		errs := make([]error, numReplicas)
		var wg sync.WaitGroup
		for i := range numReplicas {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start
				results[idx], errs[idx] = detectors[idx].Evaluate(acmeCtx, ev)
			}(i)
		}
		close(start)
		wg.Wait()

		var conflicts, dupes int
		var sharedCardID string
		for i := range numReplicas {
			if errs[i] != nil {
				t.Fatalf("replica %d Evaluate error: %v", i, errs[i])
			}
			if results[i].Card == nil || results[i].Card.ID == "" {
				t.Fatalf("replica %d missing Card in result: %+v", i, results[i])
			}
			if sharedCardID == "" {
				sharedCardID = results[i].Card.ID
			} else if results[i].Card.ID != sharedCardID {
				t.Fatalf("replica %d returned divergent card ID %q vs %q", i, results[i].Card.ID, sharedCardID)
			}
			switch results[i].Outcome {
			case conflict.OutcomeConflict:
				conflicts++
			case conflict.OutcomeDuplicate:
				dupes++
			default:
				t.Fatalf("replica %d unexpected outcome %q", i, results[i].Outcome)
			}
		}
		if conflicts != 1 || dupes != numReplicas-1 {
			t.Fatalf("expected 1 conflict winner and %d duplicates; got conflicts=%d dupes=%d",
				numReplicas-1, conflicts, dupes)
		}

		cards, err := detectors[0].ListCards(acmeCtx, conflict.CardFilter{})
		if err != nil || len(cards) != 1 || cards[0].ID != sharedCardID {
			t.Fatalf("expected exactly 1 conflict card (%s), got %+v err=%v", sharedCardID, cards, err)
		}
		unacked, err := fx.queue.ListUnacked(acmeCtx, testDeviceA, 20)
		if err != nil || len(unacked) != 1 || unacked[0].Type != conflict.CommandTypeConfigConflict {
			t.Fatalf("expected exactly 1 config_conflict command across %d replicas, got %+v err=%v", numReplicas, unacked, err)
		}
	})
}

// Finding 3 (MEDIUM): Replaying a `(device_id, seq)` event whose conflict card
// still has CommandCSeq == 0 AFTER Resolver.Resolve already resolved the card
// returns OutcomeDuplicate immediately without enqueueing config_conflict or
// emitting config.conflict; and botConflictApplier never overwrites an already-
// resolved local conflict card or emits a stale conflict event.
func TestBugbotR2_3_ReplayAfterResolvedCardWithZeroCommandCSeqDoesNotReemit(t *testing.T) {
	ctx := context.Background()
	acmeCtx := ports.WithAccount(ctx, testAcctAcme)

	t.Run("cloud_detector_does_not_reemit_after_resolve", func(t *testing.T) {
		fx := openSQLiteCloudFixture(t)
		sqlStore, err := conflict.NewSQLStore(fx.coreStore.DB(), fx.clock)
		if err != nil {
			t.Fatalf("NewSQLStore: %v", err)
		}
		flaky := newFlakyCommands(fx.queue)
		det, err := conflict.NewDetector(conflict.DetectorConfig{
			Configs: sqlStore, Conflicts: sqlStore, Commands: flaky, Tx: sqlStore, Bus: fx.bus, Clock: fx.clock,
		})
		if err != nil {
			t.Fatalf("NewDetector: %v", err)
		}
		res, err := conflict.NewResolver(conflict.ResolverConfig{
			Configs: sqlStore, Conflicts: sqlStore, Commands: fx.queue, Devices: sqlStore, Idempotency: sqlStore, Tx: sqlStore, Bus: fx.bus, Clock: fx.clock,
		})
		if err != nil {
			t.Fatalf("NewResolver: %v", err)
		}

		staleEvt := conflict.ConfigEvent{
			DeviceID:     testDeviceA,
			BotID:        testBotAtlas,
			ObjectType:   conflict.ObjectTypeBot,
			ObjectID:     testBotAtlas,
			Field:        "instructions",
			BaseVersion:  3,
			LocalVersion: 4,
			Text:         "Offline edit whose enqueue initially failed",
			Seq:          601,
			At:           fx.clock.Now().UTC(),
		}

		// Step 1: Enqueue fails transiently so card is persisted open with CommandCSeq == 0.
		transientErr := errors.New("transient enqueue failure")
		flaky.SetError(testDeviceA, transientErr)
		if _, err := det.Evaluate(acmeCtx, staleEvt); !errors.Is(err, transientErr) {
			t.Fatalf("expected transient enqueue error, got %v", err)
		}
		cards, err := det.ListCards(acmeCtx, conflict.CardFilter{Status: conflict.CardStatusOpen})
		if err != nil || len(cards) != 1 || cards[0].CommandCSeq != 0 {
			t.Fatalf("expected 1 open card with CommandCSeq=0, got %+v err=%v", cards, err)
		}
		cardID := cards[0].ID

		// Step 2: Person resolves the card from cloud UI while CommandCSeq is still 0.
		flaky.SetError(testDeviceA, nil)
		resolved, err := res.Resolve(acmeCtx, conflict.ResolveRequest{
			CardID:         cardID,
			Choice:         conflict.ChoiceMine,
			Actor:          testUserOwner,
			IdempotencyKey: "idem-r2-3-resolve",
		})
		if err != nil || resolved.Version != 5 {
			t.Fatalf("Resolve failed: res=%+v err=%v", resolved, err)
		}

		// Step 3: Subscribe to config.conflict on ports.Bus and replay staleEvt.
		subCtx, subCancel := context.WithCancel(ctx)
		defer subCancel()
		conflictSub, err := fx.bus.Subscribe(subCtx, string(gen.EventTypeConfigConflict))
		if err != nil {
			t.Fatalf("bus.Subscribe(config.conflict): %v", err)
		}
		defer func() { _ = conflictSub.Unsubscribe() }()

		callsBefore := flaky.Calls(testDeviceA)
		replayRes, err := det.Evaluate(acmeCtx, staleEvt)
		if err != nil {
			t.Fatalf("replayed Evaluate failed: %v", err)
		}
		if replayRes.Outcome != conflict.OutcomeDuplicate || replayRes.Card == nil || replayRes.Card.Status != conflict.CardStatusResolved {
			t.Fatalf("expected OutcomeDuplicate for already-resolved card, got %+v", replayRes)
		}
		if replayRes.Command != nil {
			t.Fatalf("expected nil Command on replay of resolved card, got %+v", replayRes.Command)
		}
		if flaky.Calls(testDeviceA) != callsBefore {
			t.Fatalf("replayed resolved card unexpectedly called cmds.Enqueue: before=%d after=%d", callsBefore, flaky.Calls(testDeviceA))
		}
		select {
		case msg := <-conflictSub.Messages():
			t.Fatalf("unexpected stale config.conflict bus message emitted on replay of resolved card: %s", string(msg.Payload))
		case <-time.After(50 * time.Millisecond):
		}

		cardAfter, err := sqlStore.GetCard(acmeCtx, cardID)
		if err != nil || cardAfter.Status != conflict.CardStatusResolved || cardAfter.CommandCSeq != 0 {
			t.Fatalf("expected resolved card unchanged with CommandCSeq=0, got %+v err=%v", cardAfter, err)
		}
	})

	t.Run("bot_applier_does_not_overwrite_resolved_card", func(t *testing.T) {
		clk := newFixedClock(time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC))
		bus := fakes.NewMemoryBus(clk)
		dir := t.TempDir()
		ba, err := botapp.New(ctx, botapp.Config{
			DataDir:          dir,
			SQLiteDSN:        filepath.Join(dir, "hugod_r2_3.db"),
			InstallToken:     "test-token-r2-3",
			DisableTelemetry: true,
			Clock:            clk,
			Bus:              bus,
			Logger:           slog.New(slog.NewTextHandler(io.Discard, nil)),
			Registrars:       []func(*botapp.App) error{commands.WireBot, conflict.WireBot},
		})
		if err != nil {
			t.Fatalf("botapp.New: %v", err)
		}
		defer func() { _ = ba.Close(ctx) }()

		reg := commands.RegistryFromApp(ba)
		confApplier, _ := reg.Lookup(conflict.CommandTypeConfigConflict)
		applyApplier, _ := reg.Lookup(conflict.CommandTypeConfigApply)

		cardID := "card-bot-already-resolved-r2-3"
		rawConf, _ := json.Marshal(conflict.ConflictCommandPayload{
			CardID:       cardID,
			ObjectType:   conflict.ObjectTypeBot,
			ObjectID:     testBotAtlas,
			Field:        "instructions",
			BaseVersion:  3,
			LocalVersion: 4,
			CloudVersion: 4,
			LocalText:    "Local draft",
			CloudText:    "Cloud v4",
			CreatedAt:    clk.Now().UTC(),
		})
		if _, err := confApplier(acmeCtx, ports.Command{
			AccountID: testAcctAcme, DeviceID: testDeviceA, CSeq: 1, Type: conflict.CommandTypeConfigConflict, Payload: rawConf,
		}); err != nil {
			t.Fatalf("initial config_conflict: %v", err)
		}

		rawApply, _ := json.Marshal(conflict.ConfigApplyCommandPayload{
			CardID:      cardID,
			ObjectType:  conflict.ObjectTypeBot,
			ObjectID:    testBotAtlas,
			Field:       "instructions",
			BaseVersion: 4,
			Version:     5,
			Text:        "Resolved v5",
			Choice:      conflict.ChoiceMine,
			ResolvedBy:  testUserOwner,
			ResolvedAt:  clk.Now().UTC(),
		})
		if _, err := applyApplier(acmeCtx, ports.Command{
			AccountID: testAcctAcme, DeviceID: testDeviceA, CSeq: 2, Type: conflict.CommandTypeConfigApply, Payload: rawApply,
		}); err != nil {
			t.Fatalf("config.apply: %v", err)
		}

		// Subscribe AFTER resolution so any stale event from late config_conflict is caught.
		subCtx, subCancel := context.WithCancel(ctx)
		defer subCancel()
		botConfSub, err := bus.Subscribe(subCtx, string(gen.EventTypeConfigConflict))
		if err != nil {
			t.Fatalf("bus.Subscribe: %v", err)
		}
		defer func() { _ = botConfSub.Unsubscribe() }()

		lateRes, err := confApplier(acmeCtx, ports.Command{
			AccountID: testAcctAcme, DeviceID: testDeviceA, CSeq: 3, Type: conflict.CommandTypeConfigConflict, Payload: rawConf,
		})
		if err != nil || lateRes.Rejected {
			t.Fatalf("late config_conflict ack failed: res=%+v err=%v", lateRes, err)
		}

		storedCard, err := conflict.BotConflictStoreFromApp(ba).GetCard(acmeCtx, cardID)
		if err != nil || storedCard.Status != conflict.CardStatusResolved {
			t.Fatalf("late config_conflict overwrote resolved card: card=%+v err=%v", storedCard, err)
		}
		select {
		case msg := <-botConfSub.Messages():
			t.Fatalf("unexpected stale config.conflict bus event on bot for resolved card: %s", string(msg.Payload))
		case <-time.After(50 * time.Millisecond):
		}
	})
}

// cancelOnEnqueueCommands wraps a ports.Commands and invokes a hook on Enqueue
// so tests can deterministically simulate context cancellation right before or
// right after Enqueue completes.
type cancelOnEnqueueCommands struct {
	inner ports.Commands
	mu    sync.Mutex
	hook  func(ctx context.Context, deviceID, cmdType string, payload json.RawMessage) (ports.Command, error, bool)
	calls int
}

func (c *cancelOnEnqueueCommands) Enqueue(ctx context.Context, deviceID, cmdType string, payload json.RawMessage) (ports.Command, error) {
	c.mu.Lock()
	c.calls++
	h := c.hook
	c.mu.Unlock()
	if h != nil {
		if cmd, err, handled := h(ctx, deviceID, cmdType, payload); handled {
			return cmd, err
		}
	}
	return c.inner.Enqueue(ctx, deviceID, cmdType, payload)
}

func (c *cancelOnEnqueueCommands) SetHook(h func(ctx context.Context, deviceID, cmdType string, payload json.RawMessage) (ports.Command, error, bool)) {
	c.mu.Lock()
	c.hook = h
	c.mu.Unlock()
}

func (c *cancelOnEnqueueCommands) Calls() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

// TestBugbotR3_1_CanceledContextRollbackAndCrashLeaseReclaim verifies that:
//  1. When cmds.Enqueue fails due to ctx cancellation/timeout during initial
//     Evaluate OR during handleExistingSourceCard recovery, the rollback runs
//     on a detached bounded context so command_cseq resets to 0 instead of
//     wedging permanently at -1.
//  2. When ctx cancels right after cmds.Enqueue succeeds, persisting the
//     positive cmd.CSeq also runs on a detached bounded context so the card is
//     not left at -1.
//  3. Even if a replica crashes hard mid-enqueue without running rollback
//     (leaving command_cseq == -1), active leases within the 30s TTL are NOT
//     double-enqueued, while expired leases (> 30s) self-heal atomically under
//     concurrent multi-replica replay (-race) with strictly ONE command emitted.
func TestBugbotR3_1_CanceledContextRollbackAndCrashLeaseReclaim(t *testing.T) {
	ctx := context.Background()
	acmeCtx := ports.WithAccount(ctx, testAcctAcme)

	t.Run("canceled_ctx_during_initial_and_recovery_enqueue_rolls_back_to_zero", func(t *testing.T) {
		fx := openSQLiteCloudFixture(t)
		sqlStore, err := conflict.NewSQLStore(fx.coreStore.DB(), fx.clock)
		if err != nil {
			t.Fatalf("NewSQLStore: %v", err)
		}
		hookCmds := &cancelOnEnqueueCommands{inner: fx.queue}
		det, err := conflict.NewDetector(conflict.DetectorConfig{
			Configs:   sqlStore,
			Conflicts: sqlStore,
			Commands:  hookCmds,
			Tx:        sqlStore,
			Bus:       fx.bus,
			Clock:     fx.clock,
		})
		if err != nil {
			t.Fatalf("NewDetector: %v", err)
		}

		staleEvt := conflict.ConfigEvent{
			DeviceID:    testDeviceA,
			Seq:         1001,
			ObjectType:  conflict.ObjectTypeBot,
			ObjectID:    testBotAtlas,
			Field:       "instructions",
			BaseVersion: 3,
			Text:        "Offline edit with canceled ctx",
		}

		// Step 1: Initial Evaluate cancels caller ctx right when Enqueue runs.
		callCtx1, cancel1 := context.WithCancel(acmeCtx)
		hookCmds.SetHook(func(ctx context.Context, _ string, _ string, _ json.RawMessage) (ports.Command, error, bool) {
			cancel1()
			return ports.Command{}, context.Canceled, true
		})
		if _, err := det.Evaluate(callCtx1, staleEvt); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled from initial Evaluate, got %v", err)
		}

		// Card must be persisted open with CommandCSeq == 0 (NOT wedged at -1!).
		cards, err := sqlStore.ListCards(acmeCtx, conflict.CardFilter{})
		if err != nil || len(cards) != 1 {
			t.Fatalf("expected 1 card, got %+v err=%v", cards, err)
		}
		if cards[0].CommandCSeq != 0 || cards[0].CommandClaimedAt != nil {
			t.Fatalf("expected detached rollback to reset CommandCSeq=0 & CommandClaimedAt=nil, got %+v", cards[0])
		}

		// Step 2: Recovery attempt via handleExistingSourceCard ALSO cancels ctx during Enqueue.
		callCtx2, cancel2 := context.WithCancel(acmeCtx)
		hookCmds.SetHook(func(ctx context.Context, _ string, _ string, _ json.RawMessage) (ports.Command, error, bool) {
			cancel2()
			return ports.Command{}, context.DeadlineExceeded, true
		})
		if _, err := det.Evaluate(callCtx2, staleEvt); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded from recovery Evaluate, got %v", err)
		}
		cardAfter2, err := sqlStore.GetCard(acmeCtx, cards[0].ID)
		if err != nil || cardAfter2.CommandCSeq != 0 || cardAfter2.CommandClaimedAt != nil {
			t.Fatalf("expected recovery detached rollback to reset CommandCSeq=0, got %+v err=%v", cardAfter2, err)
		}

		// Step 3: Healthy replay recovers delivery cleanly and assigns positive CSeq.
		hookCmds.SetHook(nil)
		res3, err := det.Evaluate(acmeCtx, staleEvt)
		if err != nil {
			t.Fatalf("healthy replay Evaluate failed: %v", err)
		}
		if res3.Outcome != conflict.OutcomeConflict || res3.Command == nil || res3.Card == nil || res3.Card.CommandCSeq <= 0 {
			t.Fatalf("expected recovered OutcomeConflict with positive CommandCSeq, got %+v", res3)
		}
		persisted, err := sqlStore.GetCard(acmeCtx, cards[0].ID)
		if err != nil || persisted.CommandCSeq != res3.Command.CSeq || persisted.CommandClaimedAt != nil {
			t.Fatalf("expected persisted CommandCSeq=%d and nil CommandClaimedAt, got %+v err=%v", res3.Command.CSeq, persisted, err)
		}
	})

	t.Run("canceled_ctx_right_after_enqueue_still_persists_positive_cseq", func(t *testing.T) {
		fx := openSQLiteCloudFixture(t)
		sqlStore, err := conflict.NewSQLStore(fx.coreStore.DB(), fx.clock)
		if err != nil {
			t.Fatalf("NewSQLStore: %v", err)
		}
		hookCmds := &cancelOnEnqueueCommands{inner: fx.queue}
		det, err := conflict.NewDetector(conflict.DetectorConfig{
			Configs:   sqlStore,
			Conflicts: sqlStore,
			Commands:  hookCmds,
			Tx:        sqlStore,
			Bus:       fx.bus,
			Clock:     fx.clock,
		})
		if err != nil {
			t.Fatalf("NewDetector: %v", err)
		}

		callCtx, cancel := context.WithCancel(acmeCtx)
		hookCmds.SetHook(func(ctx context.Context, deviceID, cmdType string, payload json.RawMessage) (ports.Command, error, bool) {
			cmd, eErr := fx.queue.Enqueue(ctx, deviceID, cmdType, payload)
			cancel() // caller ctx cancels right after Enqueue succeeds
			return cmd, eErr, true
		})

		staleEvt := conflict.ConfigEvent{
			DeviceID:    testDeviceA,
			Seq:         1002,
			ObjectType:  conflict.ObjectTypeBot,
			ObjectID:    testBotAtlas,
			Field:       "instructions",
			BaseVersion: 3,
			Text:        "Offline edit cancel after enqueue",
		}
		res, err := det.Evaluate(callCtx, staleEvt)
		if err != nil {
			t.Fatalf("expected Evaluate to persist CSeq on detached ctx, got err=%v", err)
		}
		if res.Command == nil || res.Card == nil || res.Card.CommandCSeq != res.Command.CSeq || res.Card.CommandCSeq <= 0 {
			t.Fatalf("expected positive persisted CommandCSeq, got %+v", res)
		}

		// Replay must return OutcomeDuplicate and NOT enqueue a second command.
		hookCmds.SetHook(nil)
		replay, err := det.Evaluate(acmeCtx, staleEvt)
		if err != nil || replay.Outcome != conflict.OutcomeDuplicate || replay.Command != nil {
			t.Fatalf("expected OutcomeDuplicate with nil Command, got %+v err=%v", replay, err)
		}
		if hookCmds.Calls() != 1 {
			t.Fatalf("expected strictly 1 Enqueue call, got %d", hookCmds.Calls())
		}
	})

	t.Run("hard_crash_wedged_in_flight_lease_reclaimed_after_ttl_under_race", func(t *testing.T) {
		fx := openSQLiteCloudFixture(t)
		sqlStore, err := conflict.NewSQLStore(fx.coreStore.DB(), fx.clock)
		if err != nil {
			t.Fatalf("NewSQLStore: %v", err)
		}

		// Simulate a hard pod crash right after inserting a card with command_cseq == -1
		// (rollback never ran).
		t0 := fx.clock.Now().UTC()
		staleEvt := conflict.ConfigEvent{
			DeviceID:    testDeviceA,
			Seq:         1003,
			ObjectType:  conflict.ObjectTypeBot,
			ObjectID:    testBotAtlas,
			Field:       "instructions",
			BaseVersion: 3,
			Text:        "Offline edit before hard crash",
		}
		crashedCard := conflict.ConflictCard{
			ID:               "01JTESTCRASHWEDGECARD00001",
			AccountID:        testAcctAcme,
			DeviceID:         testDeviceA,
			BotID:            testBotAtlas,
			ObjectType:       conflict.ObjectTypeBot,
			ObjectID:         testBotAtlas,
			Field:            "instructions",
			BaseVersion:      3,
			LocalVersion:     4,
			CloudVersion:     4,
			LocalText:        staleEvt.Text,
			CloudText:        "Cloud v4 instructions",
			SourceSeq:        staleEvt.Seq,
			CommandCSeq:      -1,
			CommandClaimedAt: &t0,
			Status:           conflict.CardStatusOpen,
			CreatedAt:        t0,
		}
		if err := sqlStore.PutCard(acmeCtx, crashedCard); err != nil {
			t.Fatalf("PutCard crashed card: %v", err)
		}

		// Within 30s TTL (at +10s), replay must treat the lease as active and NOT double-enqueue.
		fx.clock.Advance(10 * time.Second)
		countingCmds := &cancelOnEnqueueCommands{inner: fx.queue}
		det0, err := conflict.NewDetector(conflict.DetectorConfig{
			Configs:   sqlStore,
			Conflicts: sqlStore,
			Commands:  countingCmds,
			Tx:        sqlStore,
			Bus:       fx.bus,
			Clock:     fx.clock,
		})
		if err != nil {
			t.Fatalf("NewDetector: %v", err)
		}
		resActive, err := det0.Evaluate(acmeCtx, staleEvt)
		if err != nil {
			t.Fatalf("Evaluate within lease TTL failed: %v", err)
		}
		if resActive.Outcome != conflict.OutcomeDuplicate || resActive.Command != nil || countingCmds.Calls() != 0 {
			t.Fatalf("expected OutcomeDuplicate with 0 enqueues while lease is fresh, got res=%+v calls=%d", resActive, countingCmds.Calls())
		}

		// Advance past the 30s lease TTL (+25s -> total +35s) and race 6 independent
		// RoleHub replicas against the same shared SQLite DB.
		fx.clock.Advance(25 * time.Second)
		const replicas = 6
		start := make(chan struct{})
		type outcome struct {
			res conflict.EvalResult
			err error
		}
		results := make([]outcome, replicas)
		var wg sync.WaitGroup
		for i := 0; i < replicas; i++ {
			storeI, sErr := conflict.NewSQLStore(fx.coreStore.DB(), fx.clock)
			if sErr != nil {
				t.Fatalf("replica %d NewSQLStore: %v", i, sErr)
			}
			detI, dErr := conflict.NewDetector(conflict.DetectorConfig{
				Configs:   storeI,
				Conflicts: storeI,
				Commands:  countingCmds,
				Tx:        storeI,
				Bus:       fx.bus,
				Clock:     fx.clock,
			})
			if dErr != nil {
				t.Fatalf("replica %d NewDetector: %v", i, dErr)
			}
			wg.Add(1)
			go func(idx int, d *conflict.Detector) {
				defer wg.Done()
				<-start
				r, e := d.Evaluate(acmeCtx, staleEvt)
				results[idx] = outcome{res: r, err: e}
			}(i, detI)
		}
		close(start)
		wg.Wait()

		var recovered, dups int
		for i, out := range results {
			if out.err != nil {
				t.Fatalf("replica %d returned error: %v", i, out.err)
			}
			switch out.res.Outcome {
			case conflict.OutcomeConflict:
				recovered++
				if out.res.Command == nil || out.res.Card == nil || out.res.Card.CommandCSeq <= 0 {
					t.Fatalf("replica %d recovered without valid command/cseq: %+v", i, out.res)
				}
			case conflict.OutcomeDuplicate:
				dups++
			default:
				t.Fatalf("replica %d unexpected outcome %q", i, out.res.Outcome)
			}
		}
		if recovered != 1 || dups != replicas-1 {
			t.Fatalf("expected strictly 1 replica to reclaim expired lease (got recovered=%d dups=%d)", recovered, dups)
		}
		if countingCmds.Calls() != 1 {
			t.Fatalf("expected strictly 1 config_conflict Enqueue across all %d racing replicas, got %d", replicas, countingCmds.Calls())
		}

		// Verify stale ReleaseCardEnqueue(t0) from the dead/paused replica CANNOT
		// clobber the newly persisted positive CommandCSeq!
		if err := sqlStore.ReleaseCardEnqueue(acmeCtx, crashedCard.ID, t0); err != nil {
			t.Fatalf("stale ReleaseCardEnqueue returned error: %v", err)
		}
		finalCard, err := sqlStore.GetCard(acmeCtx, crashedCard.ID)
		if err != nil || finalCard.CommandCSeq <= 0 {
			t.Fatalf("stale ReleaseCardEnqueue clobbered persisted CommandCSeq: %+v err=%v", finalCard, err)
		}
	})

	t.Run("memory_and_bot_sqlite_claim_lease_and_stale_release_safety", func(t *testing.T) {
		clk := newFixedClock(time.Date(2026, 12, 12, 21, 0, 0, 0, time.UTC))
		t0 := clk.Now().UTC()
		t1 := t0.Add(35 * time.Second)

		mem := conflict.NewMemoryConflictStore()
		c := conflict.ConflictCard{
			ID:           "card-mem-lease-1",
			AccountID:    testAcctAcme,
			DeviceID:     testDeviceA,
			ObjectType:   conflict.ObjectTypePolicyRule,
			ObjectID:     "pol-lease",
			BaseVersion:  1,
			LocalVersion: 2,
			CloudVersion: 2,
			SourceSeq:    42,
			CommandCSeq:  -1,
			Status:       conflict.CardStatusOpen,
			CreatedAt:    t0,
		}
		if err := mem.PutCard(acmeCtx, c); err != nil {
			t.Fatalf("mem.PutCard: %v", err)
		}
		if ok, err := mem.ClaimCardEnqueue(acmeCtx, c.ID, t0.Add(5*time.Second), t0.Add(-25*time.Second)); err != nil || ok {
			t.Fatalf("expected fresh mem lease NOT reclaimable, got ok=%v err=%v", ok, err)
		}
		if ok, err := mem.ClaimCardEnqueue(acmeCtx, c.ID, t1, t1.Add(-30*time.Second)); err != nil || !ok {
			t.Fatalf("expected expired mem lease reclaimable, got ok=%v err=%v", ok, err)
		}
		// Stale release with old t0 must NOT clobber t1's claim.
		if err := mem.ReleaseCardEnqueue(acmeCtx, c.ID, t0); err != nil {
			t.Fatalf("stale mem ReleaseCardEnqueue: %v", err)
		}
		gotMem, err := mem.GetCard(acmeCtx, c.ID)
		if err != nil || gotMem.CommandCSeq != -1 {
			t.Fatalf("stale release clobbered active t1 lease in memory: %+v err=%v", gotMem, err)
		}
		// Current owner releasing with t1 succeeds.
		if err := mem.ReleaseCardEnqueue(acmeCtx, c.ID, t1); err != nil {
			t.Fatalf("owner mem ReleaseCardEnqueue: %v", err)
		}
		gotMem, _ = mem.GetCard(acmeCtx, c.ID)
		if gotMem.CommandCSeq != 0 {
			t.Fatalf("expected owner release to reset CommandCSeq=0, got %+v", gotMem)
		}

		// Also verify SQLiteBotConflictStore.
		dir := t.TempDir()
		ba, err := botapp.New(ctx, botapp.Config{
			DataDir:          dir,
			SQLiteDSN:        filepath.Join(dir, "bot_lease.db"),
			InstallToken:     "tok-lease",
			DisableTelemetry: true,
			Clock:            clk,
			Bus:              fakes.NewMemoryBus(clk),
			Logger:           slog.New(slog.NewTextHandler(io.Discard, nil)),
			Registrars:       []func(*botapp.App) error{commands.WireBot, conflict.WireBot},
		})
		if err != nil {
			t.Fatalf("botapp.New: %v", err)
		}
		defer func() { _ = ba.Close(ctx) }()

		botStore := conflict.BotConflictStoreFromApp(ba)
		claimer, ok := botStore.(conflict.CardEnqueueClaimer)
		if !ok {
			t.Fatalf("expected bot conflict store to implement CardEnqueueClaimer")
		}
		if err := botStore.PutCard(acmeCtx, c); err != nil {
			t.Fatalf("botStore.PutCard: %v", err)
		}
		if ok, err := claimer.ClaimCardEnqueue(acmeCtx, c.ID, t0.Add(5*time.Second), t0.Add(-25*time.Second)); err != nil || ok {
			t.Fatalf("expected fresh bot sqlite lease NOT reclaimable, got ok=%v err=%v", ok, err)
		}
		if ok, err := claimer.ClaimCardEnqueue(acmeCtx, c.ID, t1, t1.Add(-30*time.Second)); err != nil || !ok {
			t.Fatalf("expected expired bot sqlite lease reclaimable, got ok=%v err=%v", ok, err)
		}
		if err := claimer.ReleaseCardEnqueue(acmeCtx, c.ID, t0); err != nil {
			t.Fatalf("stale bot sqlite ReleaseCardEnqueue: %v", err)
		}
		gotBot, err := botStore.GetCard(acmeCtx, c.ID)
		if err != nil || gotBot.CommandCSeq != -1 {
			t.Fatalf("stale release clobbered active t1 lease in bot sqlite: %+v err=%v", gotBot, err)
		}
	})
}

// TestBugbotR3_2_NonBotChoiceTheirsClearsDeviceText verifies that non-bot
// ObjectType records stored in `sync_config_objects` durably persist
// `clear_text`, so when cloud clears text (Text == "", ClearText == true) on a
// non-"instructions" field with a non-empty snapshot lacking "text"/"instructions"
// keys, Detector records CloudClearText == true on the ConflictCard and
// ChoiceTheirs emits config.apply with ClearText == true to clear stale device
// text in SQLiteBotConfigStore (and MemoryConfigStore).
func TestBugbotR3_2_NonBotChoiceTheirsClearsDeviceText(t *testing.T) {
	ctx := context.Background()
	acmeCtx := ports.WithAccount(ctx, testAcctAcme)

	fx := openSQLiteCloudFixture(t)
	sqlStore, err := conflict.NewSQLStore(fx.coreStore.DB(), fx.clock)
	if err != nil {
		t.Fatalf("NewSQLStore: %v", err)
	}
	det, err := conflict.NewDetector(conflict.DetectorConfig{
		Configs:   sqlStore,
		Conflicts: sqlStore,
		Commands:  fx.queue,
		Tx:        sqlStore,
		Bus:       fx.bus,
		Clock:     fx.clock,
	})
	if err != nil {
		t.Fatalf("NewDetector: %v", err)
	}
	res, err := conflict.NewResolver(conflict.ResolverConfig{
		Configs:     sqlStore,
		Conflicts:   sqlStore,
		Commands:    fx.queue,
		Tx:          sqlStore,
		Bus:         fx.bus,
		Devices:     sqlStore,
		Idempotency: sqlStore,
		Clock:       fx.clock,
	})
	if err != nil {
		t.Fatalf("NewResolver: %v", err)
	}

	const (
		objType  = conflict.ObjectTypePolicyRule
		objID    = "pol-r3-2-clear"
		objField = "rules" // non-"instructions" field
	)
	snapV1 := json.RawMessage(`{"strict":true,"scope":"org"}`) // non-empty snapshot WITHOUT "text"/"instructions" keys

	// v1 on cloud: non-empty text.
	if err := sqlStore.PutConfigIfVersion(acmeCtx, conflict.ConfigObject{
		ObjectType: objType,
		ID:         objID,
		Field:      objField,
		Version:    1,
		Text:       "Original non-empty policy rules",
		Snapshot:   snapV1,
		UpdatedBy:  "user:owner",
		UpdatedAt:  fx.clock.Now().UTC(),
	}, 0); err != nil {
		t.Fatalf("PutConfigIfVersion v1: %v", err)
	}

	// v2 on cloud: explicit text clear (Text == "", ClearText == true) while
	// keeping a non-empty snapshot without "text"/"instructions" keys.
	if err := sqlStore.PutConfigIfVersion(acmeCtx, conflict.ConfigObject{
		ObjectType: objType,
		ID:         objID,
		Field:      objField,
		Version:    2,
		Text:       "",
		ClearText:  true,
		Snapshot:   snapV1,
		UpdatedBy:  "user:owner",
		UpdatedAt:  fx.clock.Now().UTC(),
	}, 1); err != nil {
		t.Fatalf("PutConfigIfVersion v2 clear: %v", err)
	}

	// Verify sync_config_objects persisted clear_text=1 on read-back.
	cloudV2, err := sqlStore.GetConfig(acmeCtx, objType, objID)
	if err != nil {
		t.Fatalf("GetConfig v2: %v", err)
	}
	if cloudV2.Version != 2 || cloudV2.Text != "" || !cloudV2.ClearText {
		t.Fatalf("expected v2 Text=\"\" ClearText=true from sync_config_objects, got %+v", cloudV2)
	}

	// v3 on cloud: subsequent metadata-only snapshot update (Text == "", ClearText == false)
	// must PRESERVE clear_text=true since authoritative text is still cleared.
	snapV3 := json.RawMessage(`{"strict":false,"scope":"org"}`)
	if err := sqlStore.PutConfigIfVersion(acmeCtx, conflict.ConfigObject{
		ObjectType: objType,
		ID:         objID,
		Field:      objField,
		Version:    3,
		Text:       "",
		ClearText:  false,
		Snapshot:   snapV3,
		UpdatedBy:  "user:owner",
		UpdatedAt:  fx.clock.Now().UTC(),
	}, 2); err != nil {
		t.Fatalf("PutConfigIfVersion v3 metadata: %v", err)
	}
	cloudV3, err := sqlStore.GetConfig(acmeCtx, objType, objID)
	if err != nil || cloudV3.Version != 3 || cloudV3.Text != "" || !cloudV3.ClearText {
		t.Fatalf("expected v3 to preserve ClearText=true after metadata update, got %+v err=%v", cloudV3, err)
	}

	// Device A was offline at v1, edited rules to stale non-empty text, and syncs.
	evRes, err := det.Evaluate(acmeCtx, conflict.ConfigEvent{
		DeviceID:    testDeviceA,
		Seq:         2001,
		ObjectType:  objType,
		ObjectID:    objID,
		Field:       objField,
		BaseVersion: 1,
		Text:        "Stale offline policy rules on device A",
		Snapshot:    snapV1,
	})
	if err != nil {
		t.Fatalf("Detector.Evaluate: %v", err)
	}
	if evRes.Outcome != conflict.OutcomeConflict || evRes.Card == nil {
		t.Fatalf("expected OutcomeConflict, got %+v", evRes)
	}
	if !evRes.Card.CloudClearText || evRes.Card.LocalClearText {
		t.Fatalf("expected CloudClearText=true LocalClearText=false on ConflictCard, got %+v", evRes.Card)
	}

	// Resolve with ChoiceTheirs (keep cloud) WITHOUT setting ResolveRequest.ClearText.
	resolved, err := res.Resolve(acmeCtx, conflict.ResolveRequest{
		CardID:          evRes.Card.ID,
		Choice:          conflict.ChoiceTheirs,
		Actor:           testUserOwner,
		IdempotencyKey:  "idem-r3-2-theirs",
		TargetDeviceIDs: []string{testDeviceA},
	})
	if err != nil {
		t.Fatalf("Resolve(ChoiceTheirs): %v", err)
	}
	if resolved.Version != 4 || resolved.Object.Text != "" || !resolved.Object.ClearText {
		t.Fatalf("expected cloud v4 Text=\"\" ClearText=true, got %+v", resolved.Object)
	}
	if resolved.Card.Resolution == nil || !resolved.Card.Resolution.ClearText {
		t.Fatalf("expected Resolution.ClearText=true, got %+v", resolved.Card.Resolution)
	}

	// Find config.apply command enqueued for Device A and verify ClearText == true.
	var applyCmd ports.Command
	for _, cmd := range resolved.Commands {
		if cmd.DeviceID == testDeviceA && cmd.Type == conflict.CommandTypeConfigApply {
			applyCmd = cmd
			break
		}
	}
	if applyCmd.CSeq == 0 {
		t.Fatalf("expected config.apply command for %s, got %+v", testDeviceA, resolved.Commands)
	}
	var payload conflict.ConfigApplyCommandPayload
	if err := json.Unmarshal(applyCmd.Payload, &payload); err != nil {
		t.Fatalf("unmarshal config.apply payload: %v", err)
	}
	if payload.Text != "" || !payload.ClearText || payload.Version != 4 {
		t.Fatalf("expected config.apply payload Text=\"\" ClearText=true Version=4, got %+v", payload)
	}

	// Apply on hugod SQLiteBotConfigStore that holds stale non-empty text and
	// verify the stale text is CLEARED durably.
	dir := t.TempDir()
	ba, err := botapp.New(ctx, botapp.Config{
		DataDir:          dir,
		SQLiteDSN:        filepath.Join(dir, "hugod_r3_2.db"),
		InstallToken:     "tok-r3-2",
		DisableTelemetry: true,
		Clock:            fx.clock,
		Bus:              fakes.NewMemoryBus(fx.clock),
		Logger:           slog.New(slog.NewTextHandler(io.Discard, nil)),
		Registrars:       []func(*botapp.App) error{commands.WireBot, conflict.WireBot},
	})
	if err != nil {
		t.Fatalf("botapp.New: %v", err)
	}
	defer func() { _ = ba.Close(ctx) }()

	botConfigs := conflict.BotConfigStoreFromApp(ba)
	if err := botConfigs.PutConfigIfVersion(acmeCtx, conflict.ConfigObject{
		ObjectType: objType,
		ID:         objID,
		Field:      objField,
		Version:    2,
		Text:       "Stale offline policy rules on device A",
		Snapshot:   snapV1,
		UpdatedAt:  fx.clock.Now().UTC(),
	}, 0); err != nil {
		t.Fatalf("seed device A stale policy rules: %v", err)
	}

	applyApplier, ok := commands.RegistryFromApp(ba).Lookup(conflict.CommandTypeConfigApply)
	if !ok {
		t.Fatalf("missing config.apply bot applier")
	}
	if apRes, err := applyApplier(acmeCtx, applyCmd); err != nil || apRes.Rejected {
		t.Fatalf("bot apply config.apply failed: res=%+v err=%v", apRes, err)
	}
	botAfter, err := botConfigs.GetConfig(acmeCtx, objType, objID)
	if err != nil {
		t.Fatalf("botConfigs.GetConfig after apply: %v", err)
	}
	if botAfter.Version != 4 || botAfter.Text != "" || !botAfter.ClearText {
		t.Fatalf("expected device A stale non-bot text cleared to \"\" with ClearText=true v4, got %+v", botAfter)
	}

	// Also verify MemoryConfigStore preserves ClearText on non-bot objects.
	memCfg := conflict.NewMemoryConfigStore()
	if err := memCfg.PutConfigIfVersion(acmeCtx, conflict.ConfigObject{
		ObjectType: objType, ID: objID, Field: objField, Version: 1,
		Text: "Mem old rules", Snapshot: snapV1,
	}, 0); err != nil {
		t.Fatalf("memCfg v1: %v", err)
	}
	if err := memCfg.PutConfigIfVersion(acmeCtx, conflict.ConfigObject{
		ObjectType: objType, ID: objID, Field: objField, Version: 2,
		Text: "", ClearText: true, Snapshot: snapV1,
	}, 1); err != nil {
		t.Fatalf("memCfg v2 clear: %v", err)
	}
	gotMem, err := memCfg.GetConfig(acmeCtx, objType, objID)
	if err != nil || gotMem.Text != "" || !gotMem.ClearText {
		t.Fatalf("expected MemoryConfigStore Text=\"\" ClearText=true, got %+v err=%v", gotMem, err)
	}
}

// racingSourceStore wraps a SQLStore to deterministically simulate the multi-
// replica race where Replica 2's pre-tx FindBySource misses before Replica 1
// inserts a card and rolls back command_cseq = 0, so Replica 2 hits the
// existing card INSIDE runTx (either in-tx FindBySource OR PutCardIfAbsent !created).
type racingSourceStore struct {
	*conflict.SQLStore
	mu              sync.Mutex
	findCalls       int
	skipFindCount   int // first N FindBySource calls return (zero, false, nil)
	onAfterSkipFind func(callNum int)
}

func (r *racingSourceStore) FindBySource(ctx context.Context, deviceID string, seq int64, objectType conflict.ObjectType, objectID string) (conflict.ConflictCard, bool, error) {
	r.mu.Lock()
	r.findCalls++
	n := r.findCalls
	skip := n <= r.skipFindCount
	hook := r.onAfterSkipFind
	r.mu.Unlock()
	if skip {
		if hook != nil {
			hook(n)
		}
		return conflict.ConflictCard{}, false, nil
	}
	return r.SQLStore.FindBySource(ctx, deviceID, seq, objectType, objectID)
}

// TestBugbotR3_3_InTxConflictDedupRecoversPendingEnqueue verifies that when
// Detector.Evaluate encounters an already-persisted ConflictCard INSIDE runTx
// (via either in-tx FindBySource OR PutCardIfAbsent !created), it captures the
// card and delegates to handleExistingSourceCard after runTx exits so pending
// open cards (CommandCSeq == 0) recover and enqueue config_conflict, while
// already-resolved cards still return OutcomeDuplicate with zero enqueues.
func TestBugbotR3_3_InTxConflictDedupRecoversPendingEnqueue(t *testing.T) {
	ctx := context.Background()
	acmeCtx := ports.WithAccount(ctx, testAcctAcme)

	runSubcase := func(t *testing.T, name string, skipFindCount int, resolveBeforeReplica2 bool) {
		t.Run(name, func(t *testing.T) {
			fx := openSQLiteCloudFixture(t)
			sqlStore, err := conflict.NewSQLStore(fx.coreStore.DB(), fx.clock)
			if err != nil {
				t.Fatalf("NewSQLStore: %v", err)
			}

			// Replica 1 fails transiently in Enqueue, leaving an open card with CommandCSeq == 0.
			flaky1 := newFlakyCommands(fx.queue)
			flaky1.SetError(testDeviceA, errors.New("replica-1 transient enqueue failure"))
			det1, err := conflict.NewDetector(conflict.DetectorConfig{
				Configs:   sqlStore,
				Conflicts: sqlStore,
				Commands:  flaky1,
				Tx:        sqlStore,
				Bus:       fx.bus,
				Clock:     fx.clock,
			})
			if err != nil {
				t.Fatalf("NewDetector replica 1: %v", err)
			}

			staleEvt := conflict.ConfigEvent{
				DeviceID:    testDeviceA,
				Seq:         3001,
				ObjectType:  conflict.ObjectTypeBot,
				ObjectID:    testBotAtlas,
				Field:       "instructions",
				BaseVersion: 3,
				Text:        "Offline edit racing across replicas",
			}

			// Set up Replica 2's wrapper so pre-tx FindBySource misses, then
			// Replica 1 runs (creating card with CommandCSeq == 0, optionally
			// resolving it), and THEN Replica 2 enters runTx.
			racer := &racingSourceStore{
				SQLStore:      sqlStore,
				skipFindCount: skipFindCount,
			}
			var replica1Ran sync.Once
			var replica1Err error
			racer.onAfterSkipFind = func(callNum int) {
				if callNum != 1 {
					return
				}
				replica1Ran.Do(func() {
					_, _ = det1.Evaluate(acmeCtx, staleEvt)
					if resolveBeforeReplica2 {
						cards, lErr := sqlStore.ListCards(acmeCtx, conflict.CardFilter{})
						if lErr != nil || len(cards) != 1 {
							replica1Err = fmt.Errorf("expected 1 card after replica 1, got %+v err=%v", cards, lErr)
							return
						}
						res, rErr := conflict.NewResolver(conflict.ResolverConfig{
							Configs:     sqlStore,
							Conflicts:   sqlStore,
							Commands:    fx.queue,
							Tx:          sqlStore,
							Bus:         fx.bus,
							Devices:     sqlStore,
							Idempotency: sqlStore,
							Clock:       fx.clock,
						})
						if rErr != nil {
							replica1Err = rErr
							return
						}
						_, replica1Err = res.Resolve(acmeCtx, conflict.ResolveRequest{
							CardID:         cards[0].ID,
							Choice:         conflict.ChoiceMine,
							Actor:          testUserOwner,
							IdempotencyKey: "idem-r3-3-resolved-" + name,
						})
					}
				})
			}

			counting2 := &cancelOnEnqueueCommands{inner: fx.queue}
			det2, err := conflict.NewDetector(conflict.DetectorConfig{
				Configs:   sqlStore,
				Conflicts: racer,
				Commands:  counting2,
				Tx:        sqlStore,
				Bus:       fx.bus,
				Clock:     fx.clock,
			})
			if err != nil {
				t.Fatalf("NewDetector replica 2: %v", err)
			}

			subCtx, subCancel := context.WithCancel(ctx)
			defer subCancel()
			confSub, err := fx.bus.Subscribe(subCtx, string(gen.EventTypeConfigConflict))
			if err != nil {
				t.Fatalf("bus.Subscribe(config.conflict): %v", err)
			}
			defer func() { _ = confSub.Unsubscribe() }()

			res2, err := det2.Evaluate(acmeCtx, staleEvt)
			if replica1Err != nil {
				t.Fatalf("replica 1 setup failed: %v", replica1Err)
			}
			if err != nil {
				t.Fatalf("Replica 2 Evaluate failed: %v", err)
			}

			if resolveBeforeReplica2 {
				if res2.Outcome != conflict.OutcomeDuplicate || res2.Command != nil || counting2.Calls() != 0 {
					t.Fatalf("expected OutcomeDuplicate with 0 enqueues for resolved card, got res=%+v calls=%d", res2, counting2.Calls())
				}
				select {
				case msg := <-confSub.Messages():
					t.Fatalf("unexpected stale config.conflict event for resolved card: %s", string(msg.Payload))
				case <-time.After(40 * time.Millisecond):
				}
				return
			}

			if res2.Outcome != conflict.OutcomeConflict || res2.Command == nil || res2.Card == nil || res2.Card.CommandCSeq <= 0 {
				t.Fatalf("expected Replica 2 to recover pending enqueue via handleExistingSourceCard, got %+v", res2)
			}
			if counting2.Calls() != 1 {
				t.Fatalf("expected strictly 1 config_conflict Enqueue by Replica 2, got %d", counting2.Calls())
			}
			persisted, err := sqlStore.GetCard(acmeCtx, res2.Card.ID)
			if err != nil || persisted.CommandCSeq != res2.Command.CSeq {
				t.Fatalf("expected persisted CommandCSeq=%d, got %+v err=%v", res2.Command.CSeq, persisted, err)
			}
			select {
			case <-confSub.Messages():
			case <-time.After(time.Second):
				t.Fatalf("expected config.conflict event published on Replica 2 recovery")
			}
		})
	}

	// skipFindCount=1: pre-tx FindBySource misses -> Replica 1 inserts & rolls back -> in-tx FindBySource hits!
	runSubcase(t, "in_tx_find_by_source_recovers_open_card", 1, false)
	// skipFindCount=2: BOTH pre-tx AND in-tx FindBySource miss -> PutCardIfAbsent returns !created!
	runSubcase(t, "in_tx_put_card_if_absent_collision_recovers_open_card", 2, false)
	// Resolved card found via in-tx FindBySource / !created must NOT re-emit config_conflict.
	runSubcase(t, "in_tx_find_by_source_resolved_card_returns_duplicate", 1, true)
	runSubcase(t, "in_tx_put_card_if_absent_resolved_card_returns_duplicate", 2, true)
}

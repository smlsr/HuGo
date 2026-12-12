package conflict_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	botStore *bots.Store
	devStore *devices.Store
	queue    *commands.Queue
	bus      *fakes.MemoryBus
	clock    *fixedClock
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
		botStore: botStore,
		devStore: devStore,
		queue:    queue,
		bus:      bus,
		clock:    clk,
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

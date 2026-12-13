package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/placement"
	approvalsstore "github.com/hugo-ai/hugo/internal/store/approvals"
	botsstore "github.com/hugo-ai/hugo/internal/store/bots"
	computersstore "github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	devicesstore "github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

func openPlacementWireSQLite(t *testing.T, clk ports.Clock) (*corestore.Store, *botsstore.Store, *computersstore.Store, *devicesstore.Store, *approvalsstore.Store) {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "placement_wire.db")

	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.Up: %v", err)
	}
	_ = runner.Close()

	coreSt, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = coreSt.Close() })
	if err := coreSt.Migrate(ctx); err != nil {
		t.Fatalf("coreSt.Migrate: %v", err)
	}
	sqlDB, err := coreSt.DB().DB()
	if err != nil {
		t.Fatalf("coreSt.DB().DB(): %v", err)
	}
	if err := devicesstore.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("MigrateSQLiteCloudTables: %v", err)
	}

	botSt, err := botsstore.New(coreSt.DB(), botsstore.DialectSQLite, botsstore.WithClock(clk))
	if err != nil {
		t.Fatalf("botsstore.New: %v", err)
	}
	compSt, err := computersstore.NewStore(coreSt.DB(), computersstore.DialectSQLite)
	if err != nil {
		t.Fatalf("computersstore.NewStore: %v", err)
	}
	devSt, err := devicesstore.NewStore(coreSt.DB(), devicesstore.DialectSQLite, devicesstore.WithClock(clk))
	if err != nil {
		t.Fatalf("devicesstore.NewStore: %v", err)
	}
	appSt, err := approvalsstore.OpenGORM(coreSt.DB(), approvalsstore.WithClock(clk))
	if err != nil {
		t.Fatalf("approvalsstore.OpenGORM: %v", err)
	}
	return coreSt, botSt, compSt, devSt, appSt
}

func TestPlacementWireApp_LazyBusAfterAppNewAndRunBusSubscriber(t *testing.T) {
	const (
		acctID = "01JACCTWIRE000000000000001"
		botID  = "01JBOTWIRE0000000000000001"
		compID = "01JCMPWIRE0000000000000001"
		devID  = "01JDEVWIRE0000000000000001"
		runID  = "01JRUNWIRE0000000000000001"
	)

	for _, role := range []app.Role{app.RoleHub, app.RoleWorker} {
		t.Run("role_"+string(role)+"_post_new_bus_publish_and_subscriber", func(t *testing.T) {
			clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC))
			coreSt, botSt, compSt, devSt, appSt := openPlacementWireSQLite(t, clk)

			ctx := context.Background()
			now := clk.Now()
			if err := coreSt.Accounts().Put(ctx, corestore.Account{
				ID:        acctID,
				Name:      "Acme Wire",
				Slug:      "acme-wire",
				PlanID:    "pro",
				CreatedAt: now,
			}); err != nil {
				t.Fatalf("seed account: %v", err)
			}

			acctCtx := ports.WithAccount(ctx, acctID)
			pub, _, _ := ed25519.GenerateKey(rand.Reader)
			if err := devSt.Devices.Put(acctCtx, devicesstore.Device{
				ID:         devID,
				AccountID:  acctID,
				Kind:       devicesstore.DeviceKindCompanion,
				Name:       "wire-companion",
				PublicKey:  []byte(pub),
				CreatedAt:  now,
				LastSeenAt: &now,
			}); err != nil {
				t.Fatalf("seed device: %v", err)
			}
			dID := devID
			if err := compSt.Computers().Put(acctCtx, computersstore.Computer{
				ID:        compID,
				AccountID: acctID,
				Name:      "wire-companion",
				Provider:  "fly",
				Size:      "m",
				Role:      "companion",
				State:     "running",
				AlwaysOn:  true,
				DeviceID:  &dID,
				CreatedAt: now,
			}); err != nil {
				t.Fatalf("seed computer: %v", err)
			}
			if err := botSt.Bots().Put(acctCtx, botsstore.Bot{
				ID:           botID,
				AccountID:    acctID,
				Name:         "Atlas",
				Instructions: "Be helpful.",
				Placement:    string(placement.PlacementHost),
				Models:       botsstore.JSON(`{"main":{"engine":"hugo","model":"hugo/smart"}}`),
				ApprovalMode: "ask",
				MemoryOn:     true,
				Version:      1,
				CreatedAt:    now,
			}); err != nil {
				t.Fatalf("seed bot: %v", err)
			}
			if err := botSt.Runs().Put(acctCtx, botsstore.Run{
				ID:             runID,
				AccountID:      acctID,
				BotID:          botID,
				ConversationID: "01JCONVWIRE000000000000001",
				Status:         "running",
				Origin:         "chat",
				Fence:          1,
				StartedAt:      now,
			}); err != nil {
				t.Fatalf("seed run: %v", err)
			}

			// Build registrations: inject SQLite core.store first, then run the
			// real cmd/hugo-cloud composition root registrations while a.Bus == nil.
			wireRegs := make([]app.Registration, 0, len(registrations)+1)
			wireRegs = append(wireRegs, func(a *app.App) {
				a.Repos.Register("core.store", coreSt)
				a.Repos.Register("computers.store", compSt)
				a.Repos.Register("approvals.store", appSt)
			})
			wireRegs = append(wireRegs, registrations...)

			providers := testTelemetryProviders(t, "hugo-cloud-"+string(role), &syncBuffer{})
			application, err := app.New(ctx, app.Config{
				Role:        role,
				ServiceName: role.ServiceName(),
				Env:         "test",
				ListenAddr:  "127.0.0.1:0",
			},
				app.WithTelemetry(providers),
				app.WithClock(clk),
				app.WithAutoDeps(false),
				app.WithRegistrations(wireRegs...),
			)
			if err != nil {
				t.Fatalf("app.New(%s): %v", role, err)
			}
			if application.Bus != nil {
				t.Fatalf("expected a.Bus to be nil during app.New, got %T", application.Bus)
			}

			// Wire a.Bus AFTER app.New (matching real cloud composition after New).
			bus := fakes.NewMemoryBus(clk)
			application.Bus = bus

			// 1. Verify lazy bus publishing from placement.Service works end-to-end.
			rawSvc, ok := application.Repos.Lookup(placement.RepoNameService)
			if !ok {
				t.Fatalf("placement.Service not registered on %s", role)
			}
			svc, ok := rawSvc.(*placement.Service)
			if !ok || svc == nil {
				t.Fatalf("placement.Service unexpected type %T", rawSvc)
			}

			cfgSub, err := bus.Subscribe(ctx, string(gen.EventTypeConfigChanged))
			if err != nil {
				t.Fatalf("bus.Subscribe(config.changed): %v", err)
			}
			defer func() { _ = cfgSub.Unsubscribe() }()

			res, err := svc.SetBotPlacement(acctCtx, placement.SetPlacementRequest{
				BotID:          botID,
				Placement:      placement.PlacementCompanion,
				Actor:          "user:owner",
				IdempotencyKey: "wire-lazy-bus-" + string(role),
			})
			if err != nil {
				t.Fatalf("SetBotPlacement on %s: %v", role, err)
			}
			if res.Bot.Version != 2 || res.Placement != placement.PlacementCompanion {
				t.Fatalf("unexpected placement result: %+v", res)
			}

			select {
			case msg := <-cfgSub.Messages():
				var env gen.EventEnvelope
				if err := json.Unmarshal(msg.Payload, &env); err != nil {
					t.Fatalf("unmarshal config.changed envelope: %v", err)
				}
				if env.Type != string(gen.EventTypeConfigChanged) || env.BotID != botID || env.AccountID != acctID {
					t.Fatalf("unexpected config.changed envelope: %+v", env)
				}
			case <-time.After(3 * time.Second):
				t.Fatalf("timed out waiting for config.changed event published through post-New a.Bus on %s", role)
			}

			// 2. Verify InterruptedHandler.RunBusSubscriber was registered unconditionally
			//    on RoleHub/RoleWorker and consumes run.interrupted from post-New a.Bus.
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatalf("net.Listen: %v", err)
			}
			serveCtx, cancelServe := context.WithCancel(ctx)
			defer cancelServe()
			readyCh := make(chan struct{}, 1)
			serveErrCh := make(chan error, 1)
			go func() {
				serveErrCh <- application.ServeListener(serveCtx, ln)
			}()

			// Wait until HTTP listener is serving /healthz.
			client := &http.Client{Timeout: 2 * time.Second}
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				resp, rErr := client.Get("http://" + ln.Addr().String() + "/healthz")
				if rErr == nil {
					_ = resp.Body.Close()
					if resp.StatusCode == http.StatusOK {
						readyCh <- struct{}{}
						break
					}
				}
				time.Sleep(15 * time.Millisecond)
			}
			select {
			case <-readyCh:
			default:
				t.Fatalf("%s server did not become healthy", role)
			}

			// Give the role runner goroutine time to subscribe on bus before publishing.
			expectedFence := int64(2)
			intEnv := gen.EventEnvelope{
				Type:      string(gen.EventTypeRunInterrupted),
				AccountID: acctID,
				DeviceID:  devID,
				Seq:       1,
				Fence:     2,
				At:        now,
				BotID:     botID,
				RunID:     runID,
			}
			payload, err := gen.EncodeEventEnvelope(intEnv, gen.RunInterruptedEvent{
				Reason:        placement.ReasonStaleFence,
				ExpectedFence: &expectedFence,
			})
			if err != nil {
				t.Fatalf("EncodeEventEnvelope: %v", err)
			}

			// Publish until RunBusSubscriber reconciles the run and posts a rerun card.
			reconciled := false
			pubDeadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(pubDeadline) {
				_ = bus.Publish(ctx, string(gen.EventTypeRunInterrupted), payload)
				gotRun, gErr := botSt.Runs().Get(acctCtx, runID)
				if gErr == nil && gotRun.Status == placement.RunStatusInterrupted {
					cards, lErr := appSt.Approvals().List(acctCtx, ports.ListOpts{
						Filter: map[string]string{
							"run_id": runID,
							"kind":   placement.ApprovalKindRerun,
						},
					})
					if lErr == nil && len(cards.Items) == 1 {
						reconciled = true
						break
					}
				}
				time.Sleep(25 * time.Millisecond)
			}
			if !reconciled {
				t.Fatalf("RunBusSubscriber on %s did not interrupt run %s and post rerun card from post-New a.Bus", role, runID)
			}

			cancelServe()
			select {
			case sErr := <-serveErrCh:
				if sErr != nil {
					t.Fatalf("ServeListener(%s) returned error: %v", role, sErr)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("timed out waiting for ServeListener(%s) shutdown", role)
			}
		})

		t.Run("role_"+string(role)+"_nil_bus_subscriber_exits_cleanly_as_noop", func(t *testing.T) {
			clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC))
			coreSt, _, compSt, _, appSt := openPlacementWireSQLite(t, clk)

			ctx := context.Background()
			wireRegs := make([]app.Registration, 0, len(registrations)+1)
			wireRegs = append(wireRegs, func(a *app.App) {
				a.Repos.Register("core.store", coreSt)
				a.Repos.Register("computers.store", compSt)
				a.Repos.Register("approvals.store", appSt)
			})
			wireRegs = append(wireRegs, registrations...)

			providers := testTelemetryProviders(t, "hugo-cloud-"+string(role)+"-nilbus", &syncBuffer{})
			application, err := app.New(ctx, app.Config{
				Role:        role,
				ServiceName: role.ServiceName(),
				Env:         "test",
				ListenAddr:  "127.0.0.1:0",
			},
				app.WithTelemetry(providers),
				app.WithClock(clk),
				app.WithAutoDeps(false),
				app.WithRegistrations(wireRegs...),
			)
			if err != nil {
				t.Fatalf("app.New(%s): %v", role, err)
			}
			// Keep application.Bus == nil and start ServeListener: RunBusSubscriber
			// must exit cleanly as a no-op without failing ServeListener.
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatalf("net.Listen: %v", err)
			}
			serveCtx, cancelServe := context.WithCancel(ctx)
			defer cancelServe()
			serveErrCh := make(chan error, 1)
			go func() {
				serveErrCh <- application.ServeListener(serveCtx, ln)
			}()

			client := &http.Client{Timeout: 2 * time.Second}
			healthy := false
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				resp, rErr := client.Get("http://" + ln.Addr().String() + "/healthz")
				if rErr == nil {
					_ = resp.Body.Close()
					if resp.StatusCode == http.StatusOK {
						healthy = true
						break
					}
				}
				time.Sleep(15 * time.Millisecond)
			}
			if !healthy {
				t.Fatalf("%s server with nil a.Bus failed to serve /healthz", role)
			}

			cancelServe()
			select {
			case sErr := <-serveErrCh:
				if sErr != nil {
					t.Fatalf("ServeListener(%s) with nil a.Bus returned error: %v", role, sErr)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("timed out waiting for ServeListener(%s) shutdown", role)
			}
		})
	}
}

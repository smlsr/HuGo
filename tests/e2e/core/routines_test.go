// Deliverable 2 for Ticket: VER-E2E-CORE.
// E2E-02 Routines: weekday schedule fires once on a waking companion when the
// host is off (with Q3 dual-scheduler dedupe); signed webhook delivers once on
// same-minute, cross-minute, and concurrent replay while rejecting bad HMACs.
package core

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/computer/lifecycle"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/routines/cloud"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	"github.com/hugo-ai/hugo/internal/routines/ingress"
	storebots "github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	storeroutines "github.com/hugo-ai/hugo/internal/store/routines"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	computerfake "github.com/hugo-ai/hugo/pkg/ports/computer/fake"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	miscfakes "github.com/hugo-ai/hugo/pkg/ports/misc/fakes"
)

type routinesRunStore struct {
	mu   sync.Mutex
	repo *storeroutines.RoutineRunRepo
}

func (s *routinesRunStore) ClaimFire(ctx context.Context, run fire.RoutineRun) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row := storeroutines.RoutineRun{
		FireID:      run.FireID,
		AccountID:   run.AccountID,
		RoutineID:   run.RoutineID,
		TriggerID:   run.TriggerID,
		ScheduledAt: run.ScheduledAt,
		Status:      string(run.Status),
		DeviceID:    run.DeviceID,
		RunID:       run.RunID,
		CreatedAt:   run.CreatedAt,
	}
	return s.repo.ClaimFire(ctx, row)
}

func (s *routinesRunStore) Get(ctx context.Context, fireID string) (fire.RoutineRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.repo.Get(ctx, fireID)
	if err != nil {
		return fire.RoutineRun{}, err
	}
	return toFireRun(r), nil
}

func (s *routinesRunStore) List(ctx context.Context, opts ports.ListOpts) (ports.Page[fire.RoutineRun], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.repo.List(ctx, opts)
	if err != nil {
		return ports.Page[fire.RoutineRun]{}, err
	}
	out := make([]fire.RoutineRun, len(p.Items))
	for i, r := range p.Items {
		out[i] = toFireRun(r)
	}
	return ports.Page[fire.RoutineRun]{Items: out, NextCursor: p.NextCursor}, nil
}

func (s *routinesRunStore) Put(ctx context.Context, run fire.RoutineRun) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.repo.Put(ctx, storeroutines.RoutineRun{
		FireID:      run.FireID,
		AccountID:   run.AccountID,
		RoutineID:   run.RoutineID,
		TriggerID:   run.TriggerID,
		ScheduledAt: run.ScheduledAt,
		Status:      string(run.Status),
		DeviceID:    run.DeviceID,
		RunID:       run.RunID,
		CreatedAt:   run.CreatedAt,
	})
}

func toFireRun(r storeroutines.RoutineRun) fire.RoutineRun {
	return fire.RoutineRun{
		FireID:      r.FireID,
		AccountID:   r.AccountID,
		RoutineID:   r.RoutineID,
		TriggerID:   r.TriggerID,
		ScheduledAt: r.ScheduledAt,
		Status:      fire.RunStatus(r.Status),
		DeviceID:    r.DeviceID,
		RunID:       r.RunID,
		CreatedAt:   r.CreatedAt,
	}
}

func migrateRoutineCloudTablesSQLite(t *testing.T, sqlDB *sql.DB) {
	t.Helper()
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS webhook_endpoints (
			id TEXT PRIMARY KEY,
			account_id TEXT NOT NULL,
			routine_id TEXT NOT NULL,
			secret_hash TEXT NOT NULL,
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE INDEX IF NOT EXISTS idx_webhook_endpoints_account ON webhook_endpoints (account_id, routine_id)`,
		`CREATE TABLE IF NOT EXISTS inbound_emails (
			id TEXT PRIMARY KEY,
			account_id TEXT NOT NULL,
			bot_id TEXT NOT NULL,
			from_addr TEXT NOT NULL,
			subject TEXT,
			blob_sha TEXT NOT NULL,
			received_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
	}
	for _, stmt := range stmts {
		if _, err := sqlDB.Exec(stmt); err != nil {
			t.Fatalf("migrate routine cloud table: %v", err)
		}
	}
}

func runRoutinesScenario(t *testing.T) ScenarioEvidence {
	t.Helper()
	ctx := context.Background()
	acctCtx := ports.WithAccount(ctx, acmeAccountID)
	logger := newE2ELogger(io.Discard)

	steps := make([]ScenarioStep, 0, 2)

	// --- Part A: Weekday schedule fires once on companion when host is off (+ Q3 collision check) ---
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("LoadLocation America/New_York: %v", err)
	}
	// Start Friday evening before Saturday/Sunday so weekends are skipped and Monday 08:00 NY fires once.
	startNY := time.Date(2026, 12, 11, 20, 0, 0, 0, ny)
	schedClk := corefakes.NewFakeClock(startNY)
	schedBus := corefakes.NewMemoryBus(schedClk)
	schedCmds := corefakes.NewMemoryCommands(schedClk)

	firedSub, err := schedBus.Subscribe(acctCtx, cloud.EventTopicRoutineFired)
	if err != nil {
		t.Fatalf("Subscribe(routine.fired): %v", err)
	}
	t.Cleanup(func() { _ = firedSub.Unsubscribe() })

	// SQLite store backing routine_runs atomic ClaimFire.
	schedDBPath := filepath.Join(t.TempDir(), "routines-sched.db")
	mig, err := migrate.OpenBot(ctx, schedDBPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := mig.Up(ctx); err != nil {
		_ = mig.Close()
		t.Fatalf("mig.Up: %v", err)
	}
	_ = mig.Close()

	schedCore, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: schedDBPath})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = schedCore.Close() })
	rtnStore, err := storeroutines.NewFromGORM(storeroutines.DialectSQLite, schedCore.DB())
	if err != nil {
		t.Fatalf("storeroutines.NewFromGORM: %v", err)
	}
	runStore := &routinesRunStore{repo: rtnStore.Runs()}

	// Seed a stopped Fly companion computer that wakes when the host is offline.
	flyProvider := computerfake.NewProvider(
		computerfake.WithClock(computerfake.NewClock(startNY.UTC())),
	)
	compRepo := corefakes.NewMemoryRepo[computers.Computer](func(c computers.Computer) string { return c.ID })
	lifeMgr, err := lifecycle.NewManager(lifecycle.Config{
		Providers: []ports.Provider{flyProvider},
		Repo:      compRepo,
		Bus:       schedBus,
		Clock:     schedClk,
		Logger:    logger,
	})
	if err != nil {
		t.Fatalf("lifecycle.NewManager: %v", err)
	}
	t.Cleanup(func() { _ = lifeMgr.Close() })

	const companionCompID = "01J0RTN000000000000C0MP001"
	flyRef, err := flyProvider.Create(acctCtx, ports.Spec{
		Size:   ports.ComputerSizeStandard,
		Region: "iad",
		Labels: map[string]string{
			lifecycle.LabelManaged:    "true",
			lifecycle.LabelAccountID:  acmeAccountID,
			lifecycle.LabelComputerID: companionCompID,
		},
	})
	if err != nil {
		t.Fatalf("flyProvider.Create: %v", err)
	}
	if err := flyProvider.Stop(acctCtx, *flyRef); err != nil {
		t.Fatalf("flyProvider.Stop(initial sleep): %v", err)
	}
	initAt := startNY.UTC()
	comp := computers.Computer{
		ID:           companionCompID,
		AccountID:    acmeAccountID,
		Name:         "Atlas Companion",
		Provider:     flyRef.Provider,
		ProviderRef:  strPtr(flyRef.ProviderRef),
		Size:         string(ports.ComputerSizeStandard),
		Region:       strPtr(flyRef.Region),
		State:        string(ports.StateStopped),
		Role:         "companion",
		DeviceID:     strPtr(acmeCompDevID),
		LastActiveAt: &initAt,
		CreatedAt:    initAt,
	}
	if err := compRepo.Put(acctCtx, comp); err != nil {
		t.Fatalf("compRepo.Put(companion): %v", err)
	}

	const (
		schedRoutineID = "01J0RTN000000000000000001"
		schedTriggerID = "01J0TRG000000000000000001"
	)
	// Seed parent bot, routine, and trigger rows to satisfy SQLite foreign keys.
	botStoreSched, err := storebots.New(schedCore.DB(), storebots.DialectSQLite, storebots.WithClock(schedClk), storebots.WithLogger(logger))
	if err != nil {
		t.Fatalf("storebots.New: %v", err)
	}
	if err := botStoreSched.Bots().Put(acctCtx, storebots.Bot{
		ID: acmeAtlasBotID, AccountID: acmeAccountID, Name: "atlas", Instructions: "Seeded atlas",
		Models: storebots.JSON(`{}`), Placement: "host_with_failover", ApprovalMode: "ask", MemoryOn: true, Version: 1, CreatedAt: startNY.UTC(),
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	if err := rtnStore.Routines().Put(acctCtx, storeroutines.Routine{
		ID: schedRoutineID, AccountID: acmeAccountID, BotID: acmeAtlasBotID,
		Name: "morning-brief", Instruction: "Compile morning brief", Enabled: true, Retry: "safe", Version: 1,
	}); err != nil {
		t.Fatalf("seed routine: %v", err)
	}
	if err := rtnStore.Triggers().Put(acctCtx, storeroutines.RoutineTrigger{
		ID: schedTriggerID, AccountID: acmeAccountID, RoutineID: schedRoutineID,
		Kind: string(fire.TriggerSchedule), Spec: storeroutines.JSONB(`{"cron":"0 8 * * 1-5","tz":"America/New_York"}`),
	}); err != nil {
		t.Fatalf("seed trigger: %v", err)
	}

	var wakeCount atomic.Int32
	waker := cloud.CompanionWakerFunc(func(wCtx context.Context, computerID string) (ports.Endpoint, error) {
		wakeCount.Add(1)
		return lifeMgr.Wake(wCtx, computerID)
	})
	// Host is OFF -> lease holder is the sleeping companion (DeviceKind="companion", Reachable=false until woken).
	leases := cloud.LeaseResolverFunc(func(_ context.Context, botID string) (cloud.LeaseHolder, error) {
		if botID != acmeAtlasBotID {
			return cloud.LeaseHolder{}, cloud.ErrNoLeaseHolder
		}
		return cloud.LeaseHolder{
			BotID:      acmeAtlasBotID,
			AccountID:  acmeAccountID,
			DeviceID:   acmeCompDevID,
			Fence:      2,
			ExpiresAt:  schedClk.Now().Add(time.Hour),
			DeviceKind: "companion",
			ComputerID: comp.ID,
			Reachable:  true,
			Sleeping:   true,
		}, nil
	})
	disp, err := cloud.NewDispatcher(cloud.DispatcherConfig{
		Runs:     runStore,
		Leases:   leases,
		Commands: schedCmds,
		Waker:    waker,
		Bus:      schedBus,
		Clock:    schedClk,
		Logger:   logger,
	})
	if err != nil {
		t.Fatalf("cloud.NewDispatcher: %v", err)
	}
	schedRoutine := fire.Routine{
		ID:        schedRoutineID,
		AccountID: acmeAccountID,
		BotID:     acmeAtlasBotID,
		Name:      "morning-brief",
		Enabled:   true,
		Version:   1,
		Triggers: []fire.Trigger{{
			ID:        schedTriggerID,
			AccountID: acmeAccountID,
			RoutineID: schedRoutineID,
			Kind:      fire.TriggerSchedule,
			Spec:      json.RawMessage(`{"cron":"0 8 * * 1-5","tz":"America/New_York"}`),
		}},
	}
	sched, err := cloud.NewScheduler(cloud.SchedulerConfig{
		Source: cloud.RoutineSourceFunc(func(_ context.Context) ([]fire.Routine, error) {
			return []fire.Routine{schedRoutine}, nil
		}),
		Dispatcher:          disp,
		Clock:               schedClk,
		Bus:                 schedBus,
		LeaderRenewInterval: time.Hour,
		Logger:              logger,
	})
	if err != nil {
		t.Fatalf("cloud.NewScheduler: %v", err)
	}

	runCtx, cancel := context.WithCancel(ctx)
	schedDone := make(chan error, 1)
	go func() { schedDone <- sched.Run(runCtx) }()

	waitCtx, waitCancel := context.WithTimeout(ctx, 2*time.Second)
	defer waitCancel()
	if err := schedClk.WaitForWaiters(waitCtx, 1); err != nil {
		t.Fatalf("scheduler did not register initial clock waiter: %v", err)
	}

	// Advance through Saturday and Sunday 08:05 NY -> must NOT fire.
	schedClk.Set(time.Date(2026, 12, 12, 8, 5, 0, 0, ny))
	_ = schedClk.WaitForWaiters(waitCtx, 1)
	schedClk.Set(time.Date(2026, 12, 13, 8, 5, 0, 0, ny))
	_ = schedClk.WaitForWaiters(waitCtx, 1)
	if got := schedCmds.List(acmeAccountID, acmeCompDevID); len(got) != 0 {
		t.Fatalf("expected 0 weekend commands, got %d", len(got))
	}

	// Advance to Monday 08:00 America/New_York -> wakes companion and fires ONCE.
	mon0800 := time.Date(2026, 12, 14, 8, 0, 0, 0, ny)
	schedClk.Set(mon0800)
	select {
	case <-firedSub.Messages():
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for routine.fired on Monday 08:00 America/New_York")
	}
	if err := schedClk.WaitForWaiters(waitCtx, 1); err != nil {
		t.Fatalf("scheduler did not re-arm clock waiter after Monday 08:00 fire: %v", err)
	}
	// Advance 30s within the same minute and explicitly invoke Tick -> must NOT fire a second time.
	schedClk.Advance(30 * time.Second)
	sameMinRes, err := sched.Tick(ctx)
	if err != nil {
		t.Fatalf("same-minute sched.Tick error: %v", err)
	}
	if !sched.IsLeader() {
		t.Fatal("expected scheduler to remain leader during same-minute Tick")
	}
	if len(sameMinRes) != 0 {
		t.Fatalf("same-minute sched.Tick dispatched %d duplicate fire(s), want 0", len(sameMinRes))
	}
	cancel()
	if err := <-schedDone; err != nil && !errors.Is(err, context.Canceled) {
		t.Fatalf("scheduler exit error: %v", err)
	}

	compCmds := schedCmds.List(acmeAccountID, acmeCompDevID)
	if len(compCmds) != 1 || compCmds[0].Type != cloud.CommandTypeRoutineFire {
		t.Fatalf("expected 1 routine.fire command on companion, got %d", len(compCmds))
	}
	if len(schedCmds.List(acmeAccountID, acmeHostDevID)) != 0 {
		t.Fatal("offline host device must receive 0 routine commands")
	}
	if gotWakes := wakeCount.Load(); gotWakes != 1 {
		t.Fatalf("companion wake count = %d, want 1", gotWakes)
	}

	// Q3 dual-scheduler dedupe: local scheduler attempting to claim the exact same
	// deterministic fire_id on the same minute must return claimed=false.
	wantFireID := fire.FireID(schedRoutineID, schedTriggerID, mon0800, "")
	dupClaimed, err := runStore.ClaimFire(acctCtx, fire.RoutineRun{
		FireID:      wantFireID,
		AccountID:   acmeAccountID,
		RoutineID:   schedRoutineID,
		TriggerID:   schedTriggerID,
		ScheduledAt: mon0800.UTC(),
		Status:      fire.StatusPending,
	})
	if err != nil {
		t.Fatalf("duplicate ClaimFire error: %v", err)
	}
	if dupClaimed {
		t.Fatalf("duplicate local scheduler ClaimFire for %s returned true, want false", wantFireID)
	}
	allRuns, err := runStore.List(acctCtx, ports.ListOpts{Limit: 10})
	if err != nil || len(allRuns.Items) != 1 {
		t.Fatalf("routine_runs count = %d (err=%v), want 1", len(allRuns.Items), err)
	}
	steps = append(steps, ScenarioStep{
		Name:   "schedule_fires_once_host_off_on_companion",
		Passed: true,
		Detail: map[string]any{"fire_id": wantFireID, "companion_device": acmeCompDevID, "wakes": wakeCount.Load(), "runs": len(allRuns.Items)},
	})

	// --- Part B: Webhook delivers once on replay (and rejects invalid HMAC) ---
	ingNow := time.Date(2026, 12, 13, 15, 30, 0, 0, time.UTC)
	ingClk := corefakes.NewFakeClock(ingNow)
	ingDBPath := filepath.Join(t.TempDir(), "routines-ingress.db")
	ingMig, err := migrate.OpenBot(ctx, ingDBPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot(ingress): %v", err)
	}
	if _, err := ingMig.Up(ctx); err != nil {
		_ = ingMig.Close()
		t.Fatalf("ingMig.Up: %v", err)
	}
	_ = ingMig.Close()

	ingCore, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: ingDBPath})
	if err != nil {
		t.Fatalf("corestore.Open(ingress): %v", err)
	}
	t.Cleanup(func() { _ = ingCore.Close() })
	if err := ingCore.Migrate(ctx); err != nil {
		t.Fatalf("ingCore.Migrate: %v", err)
	}
	ingSQL, err := ingCore.DB().DB()
	if err != nil {
		t.Fatalf("ingCore sqlDB: %v", err)
	}
	if err := devices.MigrateSQLiteCloudTables(ctx, ingSQL); err != nil {
		t.Fatalf("devices.MigrateSQLiteCloudTables: %v", err)
	}
	migrateRoutineCloudTablesSQLite(t, ingSQL)

	ingRtnStore, err := storeroutines.NewFromGORM(storeroutines.DialectSQLite, ingCore.DB())
	if err != nil {
		t.Fatalf("storeroutines.NewFromGORM(ingress): %v", err)
	}
	ingBotStore, err := storebots.New(ingCore.DB(), storebots.DialectSQLite, storebots.WithClock(ingClk), storebots.WithLogger(logger))
	if err != nil {
		t.Fatalf("storebots.New(ingress): %v", err)
	}
	ingDevStore, err := devices.NewStore(ingCore.DB(), devices.DialectSQLite, devices.WithClock(ingClk))
	if err != nil {
		t.Fatalf("devices.NewStore(ingress): %v", err)
	}
	if err := ingCore.Accounts().Put(ctx, corestore.Account{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: ingNow}); err != nil {
		t.Fatalf("seed acme account: %v", err)
	}
	if err := ingCore.Users().Put(ctx, corestore.User{ID: acmeOwnerID, Email: acmeOwnerEmail, AuthType: "sso", Status: "active", CreatedAt: ingNow}); err != nil {
		t.Fatalf("seed owner user: %v", err)
	}
	if _, err := authzload.NewLoader(ingCore, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("LoadDefault casbin: %v", err)
	}
	ingEnf, err := enforcer.New(enforcer.Config{DB: ingCore.DB(), Logger: logger})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = ingEnf.Close(context.Background()) })

	const (
		whRoutineID = "01J0RTNWH00000000000000001"
		whTriggerID = "01J0TRGWH00000000000000001"
		whEndptID   = "01J0EPWH000000000000000001"
		whSecret    = "whsec_e2e_core_routines_fixture_0123456789abcdef"
	)
	_ = ingBotStore.Bots().Put(acctCtx, storebots.Bot{
		ID: acmeAtlasBotID, AccountID: acmeAccountID, Name: "atlas", Instructions: "Webhook bot",
		Models: storebots.JSON(`{}`), Placement: "host", ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: ingNow,
	})
	_ = ingDevStore.Devices.Put(acctCtx, devices.Device{
		ID: acmeHostDevID, AccountID: acmeAccountID, Name: "acme-host-01", Kind: devices.DeviceKindDesktop,
		PublicKey: []byte("ed25519-e2e-test-pubkey-32-bytes"), CreatedAt: ingNow,
	})
	_ = ingDevStore.BotLeases.Put(acctCtx, devices.BotLease{
		BotID: acmeAtlasBotID, AccountID: acmeAccountID, DeviceID: acmeHostDevID, Fence: 1, ExpiresAt: ingNow.Add(time.Hour),
	})
	_ = ingRtnStore.Routines().Put(acctCtx, storeroutines.Routine{
		ID: whRoutineID, AccountID: acmeAccountID, BotID: acmeAtlasBotID,
		Name: "build-watch", Instruction: "Handle build webhook", Enabled: true, Retry: "none", Version: 1,
	})
	_ = ingRtnStore.Triggers().Put(acctCtx, storeroutines.RoutineTrigger{
		ID: whTriggerID, AccountID: acmeAccountID, RoutineID: whRoutineID,
		Kind: string(fire.TriggerWebhook), Spec: storeroutines.JSONB(`{}`),
	})
	sealer, err := ingress.NewSecretSealer([]byte("e2e-webhook-sealing-master-key-32"))
	if err != nil {
		t.Fatalf("NewSecretSealer: %v", err)
	}
	sealedSec, err := sealer.Seal(acmeAccountID, whEndptID, whRoutineID, whSecret)
	if err != nil {
		t.Fatalf("sealer.Seal: %v", err)
	}
	if err := ingRtnStore.Webhooks().Put(acctCtx, storeroutines.WebhookEndpoint{
		ID: whEndptID, AccountID: acmeAccountID, RoutineID: whRoutineID, SecretHash: sealedSec, CreatedAt: ingNow,
	}); err != nil {
		t.Fatalf("seed webhook endpoint: %v", err)
	}

	ingBlobs := corefakes.NewMemoryBlobs(ingClk)
	ingBus := corefakes.NewMemoryBus(ingClk)
	ingCmds := corefakes.NewMemoryCommands(ingClk)
	ingDisp, err := cloud.NewDispatcher(cloud.DispatcherConfig{
		Runs: &routinesRunStore{repo: ingRtnStore.Runs()},
		Leases: cloud.LeaseResolverFunc(func(lCtx context.Context, botID string) (cloud.LeaseHolder, error) {
			l, lErr := ingDevStore.BotLeases.Get(lCtx, botID)
			if lErr != nil {
				return cloud.LeaseHolder{}, cloud.ErrNoLeaseHolder
			}
			return cloud.LeaseHolder{
				BotID: l.BotID, AccountID: l.AccountID, DeviceID: l.DeviceID,
				Fence: l.Fence, ExpiresAt: l.ExpiresAt, DeviceKind: "host", Reachable: true,
			}, nil
		}),
		Commands: ingCmds,
		Bus:      ingBus,
		Clock:    ingClk,
		Logger:   logger,
	})
	if err != nil {
		t.Fatalf("ingress cloud.NewDispatcher: %v", err)
	}

	ingHandler, err := ingress.NewHandler(ingress.Config{
		Routines:       ingRtnStore.Routines(),
		Triggers:       ingRtnStore.Triggers(),
		Webhooks:       ingRtnStore.Webhooks(),
		EndpointLookup: ingress.NewStoreEndpointLookup(ingCore.Accounts(), ingRtnStore.Webhooks()),
		InboundEmails:  ingRtnStore.InboundEmails(),
		BotAddresses:   ingress.NewStoreBotAddressResolver(ingCore.Accounts(), ingBotStore.Bots()),
		Blobs:          ingBlobs,
		Dispatcher:     ingDisp,
		Sealer:         sealer,
		MailVerifier:   miscfakes.NewInboundMailVerifier("e2e-mail-secret"),
		Clock:          ingClk,
		Logger:         logger,
		BaseURL:        "https://hugo.localtest.me",
	})
	if err != nil {
		t.Fatalf("ingress.NewHandler: %v", err)
	}

	telProviders, err := telemetry.Setup(ctx, "hugo-e2e-routines",
		telemetry.WithLogWriter(io.Discard),
		telemetry.WithSetGlobal(false),
		telemetry.WithDisableRetry(),
		telemetry.WithExportTimeout(50*time.Millisecond),
		telemetry.WithWarningWriter(io.Discard),
	)
	if err != nil {
		t.Fatalf("telemetry.Setup: %v", err)
	}
	t.Cleanup(func() { _ = telProviders.Shutdown(context.Background()) })

	cloudApp, err := app.New(ctx, app.Config{
		Role:        app.RoleAPI,
		ServiceName: "hugo-cloud-api",
		Env:         "local",
	}, app.WithTelemetry(telProviders), app.WithClock(ingClk), app.WithRegistrations(func(a *app.App) {
		a.Server = ingress.WrapServer(a.Server, ingHandler)
	}))
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

	var router http.Handler = chi.NewRouter()
	router = cloudApp.Router

	postWebhook := func(body []byte, sig, idemKey string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/hooks/"+whEndptID, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if sig != "" {
			req.Header.Set(ingress.HeaderSignature, sig)
		}
		if idemKey != "" {
			req.Header.Set(httpx.HeaderIdempotencyKey, idemKey)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// Negative check: invalid HMAC signature rejected 401 and stores nothing.
	badRec := postWebhook([]byte(`{"event":"build.failed"}`), "sha256=deadbeef", "bad-sig-1")
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("bad webhook signature status = %d, want 401", badRec.Code)
	}

	// Signed delivery + immediate replay + cross-minute replay -> 1 dispatch only.
	payload1 := []byte(`{"event":"build.succeeded","sha":"abc1234"}`)
	sig1 := ingress.SignPayload(whSecret, payload1)
	r1Rec := postWebhook(payload1, sig1, "delivery-build-1")
	if r1Rec.Code != http.StatusOK {
		t.Fatalf("first webhook delivery status=%d body=%s", r1Rec.Code, r1Rec.Body.String())
	}
	var r1 gen.WebhookEndpoint
	if err := json.Unmarshal(r1Rec.Body.Bytes(), &r1); err != nil {
		t.Fatalf("decode webhook response 1: %v", err)
	}
	if r1.Dispatched == nil || !*r1.Dispatched || r1.Duplicate == nil || *r1.Duplicate {
		t.Fatalf("first delivery expected dispatched=true duplicate=false, got %+v", r1)
	}

	r2Rec := postWebhook(payload1, sig1, "delivery-build-1")
	var r2 gen.WebhookEndpoint
	_ = json.Unmarshal(r2Rec.Body.Bytes(), &r2)
	if r2Rec.Code != http.StatusOK || r2.Dispatched == nil || *r2.Dispatched || r2.Duplicate == nil || !*r2.Duplicate {
		t.Fatalf("same-minute replay must be duplicate: status=%d body=%+v", r2Rec.Code, r2)
	}

	ingClk.Advance(5 * time.Minute)
	r3Rec := postWebhook(payload1, sig1, "delivery-build-1")
	var r3 gen.WebhookEndpoint
	_ = json.Unmarshal(r3Rec.Body.Bytes(), &r3)
	if r3Rec.Code != http.StatusOK || r3.Dispatched == nil || *r3.Dispatched || r3.Duplicate == nil || !*r3.Duplicate {
		t.Fatalf("cross-minute replay must be duplicate: status=%d body=%+v", r3Rec.Code, r3)
	}
	if got := len(ingCmds.List(acmeAccountID, acmeHostDevID)); got != 1 {
		t.Fatalf("commands after 3 deliveries = %d, want 1", got)
	}

	// Concurrent 8-worker replay of a body-hash-deduped event -> exactly 1 dispatch.
	payload2 := []byte(`{"event":"release.tagged","tag":"v0.1.0"}`)
	sig2 := ingress.SignPayload(whSecret, payload2)
	const workers = 8
	var wg sync.WaitGroup
	concResults := make([]gen.WebhookEndpoint, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			rec := postWebhook(payload2, sig2, "")
			if rec.Code != http.StatusOK {
				t.Errorf("concurrent webhook worker %d status=%d", idx, rec.Code)
				return
			}
			_ = json.Unmarshal(rec.Body.Bytes(), &concResults[idx])
		}(i)
	}
	wg.Wait()
	dispatched := 0
	for _, res := range concResults {
		if res.Dispatched != nil && *res.Dispatched {
			dispatched++
		}
	}
	if dispatched != 1 {
		t.Fatalf("concurrent duplicate webhook dispatched %d times, want 1", dispatched)
	}
	if got := len(ingCmds.List(acmeAccountID, acmeHostDevID)); got != 2 {
		t.Fatalf("total webhook commands for 2 distinct events = %d, want 2", got)
	}

	steps = append(steps, ScenarioStep{
		Name:   "webhook_delivers_once_on_replay",
		Passed: true,
		Detail: map[string]any{"distinct_events": 2, "commands_enqueued": 2, "bad_sig_status": badRec.Code},
	})

	return ScenarioEvidence{
		AccountID: acmeAccountID,
		Persona:   acmeOwnerEmail,
		Passed:    true,
		Steps:     steps,
	}
}

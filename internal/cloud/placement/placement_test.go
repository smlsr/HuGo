package placement_test

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	_ "modernc.org/sqlite"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/lease"
	"github.com/hugo-ai/hugo/internal/cloud/placement"
	approvalsstore "github.com/hugo-ai/hugo/internal/store/approvals"
	botsstore "github.com/hugo-ai/hugo/internal/store/bots"
	computersstore "github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	devicesstore "github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	routinesstore "github.com/hugo-ai/hugo/internal/store/routines"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	acctAcme  = "01JACCTACME000000000000001"
	acctOther = "01JACCTOTHR000000000000002"

	botAtlas = "01JBOTATLAS000000000000001"
	botBeta  = "01JBOTBETA0000000000000002"

	compHost      = "01JCMPHOST0000000000000001"
	compCompanion = "01JCMPCOMP0000000000000002"
	compGone      = "01JCMPGONE0000000000000003"
	compOther     = "01JCMPOTHR0000000000000004"

	devHost      = "01JDEVHOST0000000000000001"
	devCompanion = "01JDEVCOMP0000000000000002"
	devRevoked   = "01JDEVREVK0000000000000003"
	devOther     = "01JDEVOTHR0000000000000004"

	runMid01 = "01JRUNMID00000000000000001"
	runMid02 = "01JRUNMID00000000000000002"
	runDone  = "01JRUNDONE0000000000000003"

	rtnSafeID     = "01JRTNSAFE0000000000000001"
	rtnManualID   = "01JRTNMANL0000000000000002"
	rtnDisabledID = "01JRTNDISB0000000000000003"

	userOwner  = "01JUSROWNR0000000000000001"
	userMember = "01JUSRMEMB0000000000000002"
	userViewer = "01JUSRVIEW0000000000000003"
)

type syncLogBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncLogBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncLogBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type memAuditRecorder struct {
	mu      sync.Mutex
	entries []placement.AuditEntry
	err     error
}

func (r *memAuditRecorder) Record(_ context.Context, entry placement.AuditEntry) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return r.err
	}
	r.entries = append(r.entries, entry)
	return nil
}

func (r *memAuditRecorder) Count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.entries)
}

type memFireClaimer struct {
	mu      sync.Mutex
	claimed map[string]routinesstore.RoutineRun
	repo    *fakes.MemoryRepo[routinesstore.RoutineRun]
}

func newMemFireClaimer(repo *fakes.MemoryRepo[routinesstore.RoutineRun]) *memFireClaimer {
	return &memFireClaimer{
		claimed: make(map[string]routinesstore.RoutineRun),
		repo:    repo,
	}
}

func (c *memFireClaimer) ClaimFire(ctx context.Context, run routinesstore.RoutineRun) (bool, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return false, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	key := acct + "\x00" + run.FireID
	if _, exists := c.claimed[key]; exists {
		return false, nil
	}
	run.AccountID = acct
	c.claimed[key] = run
	if c.repo != nil {
		if err := c.repo.Put(ctx, run); err != nil {
			delete(c.claimed, key)
			return false, err
		}
	}
	return true, nil
}

type testEnv struct {
	clock       *fakes.FakeClock
	tx          *fakes.MemoryTx
	bus         *fakes.MemoryBus
	commands    *fakes.MemoryCommands
	audit       *memAuditRecorder
	logBuf      *syncLogBuf
	logger      *slog.Logger
	bots        *fakes.MemoryRepo[botsstore.Bot]
	runs        *fakes.MemoryRepo[botsstore.Run]
	computers   *fakes.MemoryRepo[computersstore.Computer]
	escrows     *fakes.MemoryRepo[computersstore.KeyEscrow]
	devices     *fakes.MemoryRepo[devicesstore.Device]
	leases      *fakes.MemoryRepo[devicesstore.BotLease]
	approvals   *fakes.MemoryRepo[approvalsstore.Approval]
	routines    *fakes.MemoryRepo[routinesstore.Routine]
	routineRuns *fakes.MemoryRepo[routinesstore.RoutineRun]
	fireClaimer *memFireClaimer

	leaseMgr    *lease.Manager
	svc         *placement.Service
	escrowSvc   *placement.EscrowService
	interrupted *placement.InterruptedHandler

	compPub  ed25519.PublicKey
	compPriv ed25519.PrivateKey
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	clock := fakes.NewFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
	tx := fakes.NewMemoryTx()
	bus := fakes.NewMemoryBus(clock)
	commands := fakes.NewMemoryCommands(clock)
	audit := &memAuditRecorder{}
	logBuf := &syncLogBuf{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	botsRepo := fakes.NewMemoryRepo[botsstore.Bot](
		func(b botsstore.Bot) string { return b.ID },
		fakes.WithTx[botsstore.Bot](tx),
		fakes.WithVersionCheck[botsstore.Bot](func(b botsstore.Bot) int64 { return b.Version }),
	)
	runsRepo := fakes.NewMemoryRepo[botsstore.Run](
		func(r botsstore.Run) string { return r.ID },
		fakes.WithTx[botsstore.Run](tx),
		fakes.WithFilterMatch[botsstore.Run](func(r botsstore.Run, k, v string) bool {
			switch k {
			case "bot_id":
				return r.BotID == v
			case "status":
				return r.Status == v
			case "origin":
				return r.Origin == v
			default:
				return true
			}
		}),
	)
	compsRepo := fakes.NewMemoryRepo[computersstore.Computer](
		func(c computersstore.Computer) string { return c.ID },
		fakes.WithTx[computersstore.Computer](tx),
		fakes.WithFilterMatch[computersstore.Computer](func(c computersstore.Computer, k, v string) bool {
			switch k {
			case "role":
				return c.Role == v
			case "state":
				return c.State == v
			default:
				return true
			}
		}),
	)
	escrowsRepo := fakes.NewMemoryRepo[computersstore.KeyEscrow](
		func(e computersstore.KeyEscrow) string { return e.ID },
		fakes.WithTx[computersstore.KeyEscrow](tx),
		fakes.WithFilterMatch[computersstore.KeyEscrow](func(e computersstore.KeyEscrow, k, v string) bool {
			switch k {
			case "device_id":
				return e.DeviceID == v
			case "name":
				return e.Name == v
			default:
				return true
			}
		}),
	)
	devsRepo := fakes.NewMemoryRepo[devicesstore.Device](
		func(d devicesstore.Device) string { return d.ID },
		fakes.WithTx[devicesstore.Device](tx),
		fakes.WithFilterMatch[devicesstore.Device](func(d devicesstore.Device, k, v string) bool {
			switch k {
			case "kind":
				return d.Kind == v
			case "revoked":
				if v == "true" {
					return d.RevokedAt != nil
				}
				return d.RevokedAt == nil
			default:
				return true
			}
		}),
	)
	leasesRepo := fakes.NewMemoryRepo[devicesstore.BotLease](
		func(l devicesstore.BotLease) string { return l.BotID },
		fakes.WithTx[devicesstore.BotLease](tx),
	)
	approvalsRepo := fakes.NewMemoryRepo[approvalsstore.Approval](
		func(a approvalsstore.Approval) string { return a.ID },
		fakes.WithTx[approvalsstore.Approval](tx),
		fakes.WithFilterMatch[approvalsstore.Approval](func(a approvalsstore.Approval, k, v string) bool {
			switch k {
			case "run_id":
				return a.RunID == v
			case "kind":
				return a.Kind == v
			case "status":
				return a.Status == v
			default:
				return true
			}
		}),
	)
	routinesRepo := fakes.NewMemoryRepo[routinesstore.Routine](
		func(r routinesstore.Routine) string { return r.ID },
		fakes.WithTx[routinesstore.Routine](tx),
	)
	routineRunsRepo := fakes.NewMemoryRepo[routinesstore.RoutineRun](
		func(r routinesstore.RoutineRun) string { return r.FireID },
		fakes.WithTx[routinesstore.RoutineRun](tx),
		fakes.WithFilterMatch[routinesstore.RoutineRun](func(r routinesstore.RoutineRun, k, v string) bool {
			switch k {
			case "run_id":
				return r.RunID != nil && *r.RunID == v
			case "routine_id":
				return r.RoutineID == v
			default:
				return true
			}
		}),
	)
	fireClaimer := newMemFireClaimer(routineRunsRepo)

	leaseMgr, err := lease.NewManager(lease.Config{
		Repo:     leasesRepo,
		Tx:       tx,
		Commands: commands,
		Devices:  devsRepo,
		Bus:      bus,
		Clock:    clock,
		Logger:   logger,
	})
	if err != nil {
		t.Fatalf("lease.NewManager: %v", err)
	}

	svc, err := placement.NewService(placement.ServiceConfig{
		Bots:         botsRepo,
		Computers:    compsRepo,
		Devices:      devsRepo,
		Leases:       leasesRepo,
		LeaseManager: leaseMgr,
		Commands:     commands,
		Tx:           tx,
		Bus:          bus,
		Audit:        audit,
		Clock:        clock,
		Logger:       logger,
	})
	if err != nil {
		t.Fatalf("placement.NewService: %v", err)
	}

	escrowSvc, err := placement.NewEscrowService(placement.EscrowConfig{
		Escrows: escrowsRepo,
		Devices: devsRepo,
		Tx:      tx,
		Audit:   audit,
		Clock:   clock,
		Logger:  logger,
	})
	if err != nil {
		t.Fatalf("placement.NewEscrowService: %v", err)
	}

	intHandler, err := placement.NewInterruptedHandler(placement.InterruptedConfig{
		Bots:        botsRepo,
		Runs:        runsRepo,
		Routines:    routinesRepo,
		RoutineRuns: routineRunsRepo,
		FireClaimer: fireClaimer,
		Approvals:   approvalsRepo,
		Leases:      leasesRepo,
		Commands:    commands,
		Escrow:      escrowSvc,
		Tx:          tx,
		Bus:         bus,
		Clock:       clock,
		Logger:      logger,
	})
	if err != nil {
		t.Fatalf("placement.NewInterruptedHandler: %v", err)
	}

	compPub, compPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}

	return &testEnv{
		clock:       clock,
		tx:          tx,
		bus:         bus,
		commands:    commands,
		audit:       audit,
		logBuf:      logBuf,
		logger:      logger,
		bots:        botsRepo,
		runs:        runsRepo,
		computers:   compsRepo,
		escrows:     escrowsRepo,
		devices:     devsRepo,
		leases:      leasesRepo,
		approvals:   approvalsRepo,
		routines:    routinesRepo,
		routineRuns: routineRunsRepo,
		fireClaimer: fireClaimer,
		leaseMgr:    leaseMgr,
		svc:         svc,
		escrowSvc:   escrowSvc,
		interrupted: intHandler,
		compPub:     compPub,
		compPriv:    compPriv,
	}
}

func (e *testEnv) seedAcmeDevicesAndComputers(t *testing.T) {
	t.Helper()
	ctx := ports.WithAccount(context.Background(), acctAcme)
	now := e.clock.Now()

	hostPub, _, _ := ed25519.GenerateKey(rand.Reader)
	if err := e.devices.Put(ctx, devicesstore.Device{
		ID:         devHost,
		AccountID:  acctAcme,
		Kind:       devicesstore.DeviceKindDesktop,
		Name:       "work-laptop",
		PublicKey:  []byte(hostPub),
		CreatedAt:  now,
		LastSeenAt: &now,
	}); err != nil {
		t.Fatalf("seed host device: %v", err)
	}
	if err := e.devices.Put(ctx, devicesstore.Device{
		ID:         devCompanion,
		AccountID:  acctAcme,
		Kind:       devicesstore.DeviceKindCompanion,
		Name:       "always-on-box",
		PublicKey:  []byte(e.compPub),
		CreatedAt:  now,
		LastSeenAt: &now,
	}); err != nil {
		t.Fatalf("seed companion device: %v", err)
	}

	devHostID := devHost
	devCompID := devCompanion
	if err := e.computers.Put(ctx, computersstore.Computer{
		ID:        compHost,
		AccountID: acctAcme,
		Name:      "work-laptop",
		Provider:  "local",
		Size:      "m",
		Role:      "host",
		State:     "running",
		DeviceID:  &devHostID,
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed host computer: %v", err)
	}
	if err := e.computers.Put(ctx, computersstore.Computer{
		ID:        compCompanion,
		AccountID: acctAcme,
		Name:      "always-on-box",
		Provider:  "fly",
		Size:      "m",
		Role:      "companion",
		State:     "running",
		AlwaysOn:  true,
		DeviceID:  &devCompID,
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed companion computer: %v", err)
	}
}

func (e *testEnv) seedBot(t *testing.T, acct, botID, pl string, computerID *string, modelsJSON string) {
	t.Helper()
	ctx := ports.WithAccount(context.Background(), acct)
	now := e.clock.Now()
	if modelsJSON == "" {
		modelsJSON = `{"main":{"engine":"hugo","model":"hugo/smart"}}`
	}
	if err := e.bots.Put(ctx, botsstore.Bot{
		ID:           botID,
		AccountID:    acct,
		Name:         "Atlas",
		Instructions: "Be helpful.",
		Placement:    pl,
		ComputerID:   computerID,
		Models:       botsstore.JSON(modelsJSON),
		ApprovalMode: "ask",
		MemoryOn:     true,
		Version:      1,
		CreatedAt:    now,
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}
}

func drainTopic(t *testing.T, sub ports.Subscription) []gen.EventEnvelope {
	t.Helper()
	var out []gen.EventEnvelope
	ch := sub.Messages()
	for {
		select {
		case msg, ok := <-ch:
			if !ok {
				return out
			}
			var env gen.EventEnvelope
			if err := json.Unmarshal(msg.Payload, &env); err == nil {
				out = append(out, env)
			}
		default:
			return out
		}
	}
}

// TestAC1_HostWithFailoverMidRunInterruptedAndRerunCard verifies AC-1:
// Given placement `host_with_failover` and the host dies mid-run, when the
// lease moves, then the run is `interrupted` and a rerun card is posted.
// Also verifies `retry: safe` routines auto-rerun while other runs raise a
// rerun card, idempotency on replay, and refusal for `host`-only bots.
func TestAC1_HostWithFailoverMidRunInterruptedAndRerunCard(t *testing.T) {
	t.Run("mid_run_host_death_marks_interrupted_and_posts_rerun_card", func(t *testing.T) {
		env := newTestEnv(t)
		env.seedAcmeDevicesAndComputers(t)
		compID := compCompanion
		env.seedBot(t, acctAcme, botAtlas, string(placement.PlacementHostWithFailover), &compID, `{"main":{"engine":"hugo","model":"hugo/smart"}}`)

		ctx := ports.WithAccount(context.Background(), acctAcme)

		subInt, err := env.bus.Subscribe(ctx, string(gen.EventTypeRunInterrupted))
		if err != nil {
			t.Fatalf("subscribe run.interrupted: %v", err)
		}
		defer func() { _ = subInt.Unsubscribe() }()
		subAppr, err := env.bus.Subscribe(ctx, string(gen.EventTypeApprovalRequested))
		if err != nil {
			t.Fatalf("subscribe approval.requested: %v", err)
		}
		defer func() { _ = subAppr.Unsubscribe() }()

		// 1. Host holds writer lease at fence=1.
		grant, err := env.leaseMgr.Grant(ctx, botAtlas, devHost)
		if err != nil || grant.Lease.Fence != 1 {
			t.Fatalf("host Grant: res=%+v err=%v", grant, err)
		}

		// 2. Host starts a chat run under fence=1 (and another run is already finished).
		now := env.clock.Now()
		doneAt := now.Add(-1 * time.Minute)
		if err := env.runs.Put(ctx, botsstore.Run{
			ID:             runMid01,
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: "01JCONV0000000000000000001",
			Status:         "running",
			Origin:         "chat",
			Fence:          1,
			StartedAt:      now,
		}); err != nil {
			t.Fatalf("seed running run: %v", err)
		}
		if err := env.runs.Put(ctx, botsstore.Run{
			ID:             runDone,
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: "01JCONV0000000000000000001",
			Status:         "done",
			Origin:         "chat",
			Fence:          1,
			StartedAt:      doneAt,
			EndedAt:        &doneAt,
		}); err != nil {
			t.Fatalf("seed done run: %v", err)
		}

		// 3. Host dies -> advance past 45s lease TTL -> coordinate failover to companion.
		env.clock.Advance(46 * time.Second)
		res, err := placement.CoordinateFailover(ctx, env.svc, env.leaseMgr, env.interrupted, env.escrowSvc, botAtlas)
		if err != nil {
			t.Fatalf("CoordinateFailover: %v", err)
		}

		if res.Companion.DeviceID != devCompanion {
			t.Fatalf("Companion.DeviceID = %q, want %q", res.Companion.DeviceID, devCompanion)
		}
		if res.LeaseTransition.Lease.DeviceID != devCompanion || res.LeaseTransition.Lease.Fence != 2 {
			t.Fatalf("LeaseTransition = %+v, want device=%s fence=2", res.LeaseTransition.Lease, devCompanion)
		}
		if res.KeyReadiness == nil || !res.KeyReadiness.Ready {
			t.Fatalf("expected KeyReadiness.Ready=true for managed hugo inference, got %+v", res.KeyReadiness)
		}
		if len(res.InterruptedRuns) != 1 {
			t.Fatalf("interrupted count = %d, want 1", len(res.InterruptedRuns))
		}
		item := res.InterruptedRuns[0]
		if item.RunID != runMid01 {
			t.Fatalf("interrupted RunID = %q, want %q", item.RunID, runMid01)
		}
		if item.Action != placement.ActionRerunCardPosted {
			t.Fatalf("Action = %q, want %q", item.Action, placement.ActionRerunCardPosted)
		}
		if item.RerunCard == nil || item.RerunCard.ID == "" {
			t.Fatalf("expected non-nil RerunCard for interrupted chat run")
		}

		// 4. Verify run status persisted as `interrupted`, while finished run is untouched.
		gotRun, err := env.runs.Get(ctx, runMid01)
		if err != nil {
			t.Fatalf("get interrupted run: %v", err)
		}
		if gotRun.Status != placement.RunStatusInterrupted {
			t.Fatalf("run status = %q, want %q", gotRun.Status, placement.RunStatusInterrupted)
		}
		if gotRun.EndedAt == nil {
			t.Fatalf("expected EndedAt to be stamped on interrupted run")
		}
		gotDone, err := env.runs.Get(ctx, runDone)
		if err != nil || gotDone.Status != "done" {
			t.Fatalf("already-done run should stay done: run=%+v err=%v", gotDone, err)
		}

		// 5. Verify rerun approval card exists, open, kind=rerun, bound to runMid01.
		appr, err := env.approvals.Get(ctx, item.RerunCard.ID)
		if err != nil {
			t.Fatalf("get rerun approval card: %v", err)
		}
		if appr.Kind != placement.ApprovalKindRerun || appr.Status != "open" || appr.RunID != runMid01 {
			t.Fatalf("unexpected rerun approval card: %+v", appr)
		}

		// 6. Verify bus events emitted: run.interrupted and approval.requested.
		intEnvs := drainTopic(t, subInt)
		if len(intEnvs) != 1 || intEnvs[0].RunID != runMid01 || intEnvs[0].Fence != 2 {
			t.Fatalf("unexpected run.interrupted envelopes: %+v", intEnvs)
		}
		apprEnvs := drainTopic(t, subAppr)
		if len(apprEnvs) != 1 || apprEnvs[0].RunID != runMid01 {
			t.Fatalf("unexpected approval.requested envelopes: %+v", apprEnvs)
		}

		// 7. Replaying HandleLeaseFailover and HandleStaleFenceEvent is strictly idempotent.
		replayOutcomes, err := env.interrupted.HandleLeaseFailover(ctx, placement.FailoverInterruptRequest{
			BotID:       botAtlas,
			NewDeviceID: devCompanion,
			NewFence:    2,
		})
		if err != nil {
			t.Fatalf("replay HandleLeaseFailover: %v", err)
		}
		if len(replayOutcomes) != 1 || !replayOutcomes[0].DuplicateSuppressed || replayOutcomes[0].RerunCard.ID != item.RerunCard.ID {
			t.Fatalf("expected DuplicateSuppressed replay returning same RerunCard, got %+v", replayOutcomes)
		}
		staleRes, err := env.interrupted.HandleStaleFenceEvent(ctx, gen.EventEnvelope{
			Type:      string(gen.EventTypeRunInterrupted),
			AccountID: acctAcme,
			BotID:     botAtlas,
			RunID:     runMid01,
			DeviceID:  devHost,
			Fence:     1,
			At:        env.clock.Now(),
		})
		if err != nil {
			t.Fatalf("HandleStaleFenceEvent replay: %v", err)
		}
		if !staleRes.DuplicateSuppressed || staleRes.RerunCard == nil || staleRes.RerunCard.ID != item.RerunCard.ID {
			t.Fatalf("expected DuplicateSuppressed with same RerunCard ID %q, got %+v", item.RerunCard.ID, staleRes)
		}
		allCards, err := env.approvals.List(ctx, ports.ListOpts{
			Filter: map[string]string{"run_id": runMid01, "kind": placement.ApprovalKindRerun},
		})
		if err != nil || len(allCards.Items) != 1 {
			t.Fatalf("expected exactly 1 rerun card after replays, got %d (err=%v)", len(allCards.Items), err)
		}
	})

	t.Run("retry_safe_routine_auto_reruns_and_manual_routine_posts_card", func(t *testing.T) {
		env := newTestEnv(t)
		env.seedAcmeDevicesAndComputers(t)
		compID := compCompanion
		env.seedBot(t, acctAcme, botAtlas, string(placement.PlacementHostWithFailover), &compID, `{"main":{"engine":"hugo","model":"hugo/smart"}}`)

		ctx := ports.WithAccount(context.Background(), acctAcme)
		now := env.clock.Now()

		// Seed routines: one `retry: safe`, one `retry: ask` (not safe), and one disabled `retry: safe`.
		if err := env.routines.Put(ctx, routinesstore.Routine{
			ID:          rtnSafeID,
			AccountID:   acctAcme,
			BotID:       botAtlas,
			Name:        "morning-digest",
			Instruction: "Summarize inbox",
			Enabled:     true,
			Retry:       "safe",
			Version:     1,
		}); err != nil {
			t.Fatalf("seed safe routine: %v", err)
		}
		if err := env.routines.Put(ctx, routinesstore.Routine{
			ID:          rtnManualID,
			AccountID:   acctAcme,
			BotID:       botAtlas,
			Name:        "send-invoices",
			Instruction: "Send invoices to customers",
			Enabled:     true,
			Retry:       "ask",
			Version:     1,
		}); err != nil {
			t.Fatalf("seed manual routine: %v", err)
		}
		if err := env.routines.Put(ctx, routinesstore.Routine{
			ID:          rtnDisabledID,
			AccountID:   acctAcme,
			BotID:       botAtlas,
			Name:        "paused-digest",
			Instruction: "Summarize news",
			Enabled:     false,
			Retry:       "safe",
			Version:     1,
		}); err != nil {
			t.Fatalf("seed disabled routine: %v", err)
		}

		// Link active runs under fence=1 to those routines.
		r1 := runMid01
		r2 := runMid02
		r3 := "01JRUNMID00000000000000003"
		safeOrigFire := "01JFIRE0000000000000000001"
		for _, spec := range []struct {
			runID     string
			routineID string
			fireID    string
		}{
			{r1, rtnSafeID, safeOrigFire},
			{r2, rtnManualID, "01JFIRE0000000000000000002"},
			{r3, rtnDisabledID, "01JFIRE0000000000000000003"},
		} {
			runIDCopy := spec.runID
			if err := env.runs.Put(ctx, botsstore.Run{
				ID:             spec.runID,
				AccountID:      acctAcme,
				BotID:          botAtlas,
				ConversationID: "01JCONV0000000000000000002",
				Status:         "running",
				Origin:         "routine",
				Fence:          1,
				StartedAt:      now,
			}); err != nil {
				t.Fatalf("seed run %s: %v", spec.runID, err)
			}
			if err := env.routineRuns.Put(ctx, routinesstore.RoutineRun{
				FireID:      spec.fireID,
				AccountID:   acctAcme,
				RoutineID:   spec.routineID,
				TriggerID:   "01JTRIG0000000000000000001",
				RunID:       &runIDCopy,
				Status:      "running",
				ScheduledAt: now,
				CreatedAt:   now,
			}); err != nil {
				t.Fatalf("seed routine_run %s: %v", spec.fireID, err)
			}
		}

		if _, err := env.leaseMgr.Grant(ctx, botAtlas, devHost); err != nil {
			t.Fatalf("host Grant: %v", err)
		}
		env.clock.Advance(46 * time.Second)
		res, err := placement.CoordinateFailover(ctx, env.svc, env.leaseMgr, env.interrupted, env.escrowSvc, botAtlas)
		if err != nil {
			t.Fatalf("CoordinateFailover: %v", err)
		}

		byRun := make(map[string]placement.InterruptedRunOutcome)
		for _, o := range res.InterruptedRuns {
			byRun[o.RunID] = o
		}
		if len(byRun) != 3 {
			t.Fatalf("expected 3 interrupted runs, got %d: %+v", len(byRun), byRun)
		}

		// Safe enabled routine -> auto_rerun with deterministic RerunFireID and routine.fire command.
		safeOut := byRun[r1]
		if safeOut.Action != placement.ActionAutoRerun {
			t.Fatalf("safe routine action = %q, want %q", safeOut.Action, placement.ActionAutoRerun)
		}
		wantFireID := placement.RerunFireID(safeOrigFire, r1, 2)
		if safeOut.RerunFireID != wantFireID {
			t.Fatalf("RerunFireID = %q, want %q", safeOut.RerunFireID, wantFireID)
		}
		if safeOut.RerunCard != nil {
			t.Fatalf("auto-rerun routine must not create rerun card, got %+v", safeOut.RerunCard)
		}

		// Verify routine.fire command was enqueued for companion device.
		cmds := env.commands.List(acctAcme, devCompanion)
		var foundRoutineFire bool
		for _, c := range cmds {
			if c.Type == placement.CommandTypeRoutineFire {
				foundRoutineFire = true
				var p map[string]any
				if err := json.Unmarshal(c.Payload, &p); err != nil {
					t.Fatalf("unmarshal routine.fire payload: %v", err)
				}
				if p["fire_id"] != wantFireID || p["routine_id"] != rtnSafeID {
					t.Fatalf("unexpected routine.fire payload: %+v", p)
				}
			}
		}
		if !foundRoutineFire {
			t.Fatalf("expected routine.fire command enqueued for companion, got %+v", cmds)
		}

		// Manual routine -> rerun card.
		manualOut := byRun[r2]
		if manualOut.Action != placement.ActionRerunCardPosted || manualOut.RerunCard == nil {
			t.Fatalf("manual routine outcome = %+v, want rerun_card_posted", manualOut)
		}

		// Disabled safe routine -> rerun card (do not auto-rerun disabled routines).
		disabledOut := byRun[r3]
		if disabledOut.Action != placement.ActionRerunCardPosted || disabledOut.RerunCard == nil {
			t.Fatalf("disabled routine outcome = %+v, want rerun_card_posted", disabledOut)
		}
	})

	t.Run("host_only_placement_refuses_failover", func(t *testing.T) {
		env := newTestEnv(t)
		env.seedAcmeDevicesAndComputers(t)
		env.seedBot(t, acctAcme, botAtlas, string(placement.PlacementHost), nil, "")

		ctx := ports.WithAccount(context.Background(), acctAcme)
		if _, err := env.leaseMgr.Grant(ctx, botAtlas, devHost); err != nil {
			t.Fatalf("host Grant: %v", err)
		}
		env.clock.Advance(46 * time.Second)

		_, err := placement.CoordinateFailover(ctx, env.svc, env.leaseMgr, env.interrupted, env.escrowSvc, botAtlas)
		if !errors.Is(err, placement.ErrFailoverNotAllowed) {
			t.Fatalf("CoordinateFailover on host-only bot = %v, want ErrFailoverNotAllowed", err)
		}
	})

	t.Run("bus_subscriber_processes_run_interrupted_envelope", func(t *testing.T) {
		env := newTestEnv(t)
		env.seedAcmeDevicesAndComputers(t)
		compID := compCompanion
		env.seedBot(t, acctAcme, botAtlas, string(placement.PlacementHostWithFailover), &compID, "")

		ctx := ports.WithAccount(context.Background(), acctAcme)
		if _, err := env.leaseMgr.Grant(ctx, botAtlas, devHost); err != nil {
			t.Fatalf("host Grant: %v", err)
		}
		env.clock.Advance(46 * time.Second)
		if _, tookOver, err := env.leaseMgr.FailoverIfExpired(ctx, lease.FailoverCandidate{
			BotID:             botAtlas,
			CompanionDeviceID: devCompanion,
			ComputerID:        compCompanion,
		}); err != nil || !tookOver {
			t.Fatalf("FailoverIfExpired: tookOver=%v err=%v", tookOver, err)
		}
		if err := env.runs.Put(ctx, botsstore.Run{
			ID:             runMid01,
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: "01JCONV0000000000000000003",
			Status:         "running",
			Origin:         "chat",
			Fence:          1,
			StartedAt:      env.clock.Now(),
		}); err != nil {
			t.Fatalf("seed run: %v", err)
		}

		subCtx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			done <- env.interrupted.RunBusSubscriber(subCtx)
		}()

		time.Sleep(15 * time.Millisecond)

		payload, err := gen.EncodeEventEnvelope(gen.EventEnvelope{
			Type:      string(gen.EventTypeRunInterrupted),
			AccountID: acctAcme,
			DeviceID:  devHost,
			Seq:       1,
			Fence:     1,
			At:        env.clock.Now(),
			BotID:     botAtlas,
			RunID:     runMid01,
		}, gen.RunInterruptedEvent{RunID: runMid01, Reason: "stale_fence"})
		if err != nil {
			t.Fatalf("EncodeEventEnvelope: %v", err)
		}
		if err := env.bus.Publish(ctx, string(gen.EventTypeRunInterrupted), payload); err != nil {
			t.Fatalf("Publish: %v", err)
		}

		deadline := time.Now().Add(2 * time.Second)
		for {
			got, gErr := env.runs.Get(ctx, runMid01)
			if gErr == nil && got.Status == placement.RunStatusInterrupted {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for RunBusSubscriber to mark run interrupted (status=%q)", got.Status)
			}
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("RunBusSubscriber returned error: %v", err)
		}
	})
}

// TestAC2_OwnKeyAnthropicWithoutEscrowReportsNoKeyOnCompanion verifies AC-2:
// Given a bot on own-key Anthropic without escrow, when it fails over, then it
// reports `no_key_on_companion` instead of silently switching model.
func TestAC2_OwnKeyAnthropicWithoutEscrowReportsNoKeyOnCompanion(t *testing.T) {
	anthropicModels := `{"main":{"engine":"anthropic","model":"claude-sonnet-4-5"}}`

	t.Run("failover_without_escrow_reports_no_key_on_companion_and_never_switches_model", func(t *testing.T) {
		env := newTestEnv(t)
		env.seedAcmeDevicesAndComputers(t)
		compID := compCompanion
		env.seedBot(t, acctAcme, botAtlas, string(placement.PlacementHostWithFailover), &compID, anthropicModels)

		ctx := ports.WithAccount(context.Background(), acctAcme)
		if _, err := env.leaseMgr.Grant(ctx, botAtlas, devHost); err != nil {
			t.Fatalf("host Grant: %v", err)
		}
		env.clock.Advance(46 * time.Second)

		res, err := placement.CoordinateFailover(ctx, env.svc, env.leaseMgr, env.interrupted, env.escrowSvc, botAtlas)
		if !errors.Is(err, placement.ErrNoKeyOnCompanion) {
			t.Fatalf("CoordinateFailover err = %v, want ErrNoKeyOnCompanion", err)
		}
		var noKeyErr *placement.NoKeyOnCompanionError
		if !errors.As(err, &noKeyErr) {
			t.Fatalf("expected *NoKeyOnCompanionError, got %T: %v", err, err)
		}
		if noKeyErr.Code != placement.CodeNoKeyOnCompanion {
			t.Fatalf("Code = %q, want %q", noKeyErr.Code, placement.CodeNoKeyOnCompanion)
		}
		if noKeyErr.CompanionDeviceID != devCompanion {
			t.Fatalf("CompanionDeviceID = %q, want %q", noKeyErr.CompanionDeviceID, devCompanion)
		}
		if len(noKeyErr.MissingProviders) != 1 || noKeyErr.MissingProviders[0] != "anthropic" {
			t.Fatalf("MissingProviders = %v, want [anthropic]", noKeyErr.MissingProviders)
		}
		if res.KeyReadiness == nil || res.KeyReadiness.Ready || res.KeyErrorCode != placement.CodeNoKeyOnCompanion {
			t.Fatalf("expected Ready=false and KeyErrorCode=%q, got readiness=%+v code=%q", placement.CodeNoKeyOnCompanion, res.KeyReadiness, res.KeyErrorCode)
		}

		// Critical invariant: bot's Models MUST NOT be silently switched to hugo or any other engine.
		gotBot, err := env.bots.Get(ctx, botAtlas)
		if err != nil {
			t.Fatalf("get bot after failover: %v", err)
		}
		if string(gotBot.Models) != anthropicModels {
			t.Fatalf("bot models silently mutated! got=%s want=%s", string(gotBot.Models), anthropicModels)
		}

		// Verify structured log recorded ha.ha_placement with outcome=no_key_on_companion.
		logs := env.logBuf.String()
		if !strings.Contains(logs, `"msg":"ha.ha_placement"`) || !strings.Contains(logs, `"outcome":"no_key_on_companion"`) {
			t.Fatalf("expected structured log ha.ha_placement with outcome=no_key_on_companion, got:\n%s", logs)
		}
	})

	t.Run("retry_safe_routine_blocked_without_escrow_reports_no_key_on_companion", func(t *testing.T) {
		env := newTestEnv(t)
		env.seedAcmeDevicesAndComputers(t)
		compID := compCompanion
		env.seedBot(t, acctAcme, botAtlas, string(placement.PlacementHostWithFailover), &compID, anthropicModels)

		ctx := ports.WithAccount(context.Background(), acctAcme)
		now := env.clock.Now()
		if err := env.routines.Put(ctx, routinesstore.Routine{
			ID:          rtnSafeID,
			AccountID:   acctAcme,
			BotID:       botAtlas,
			Name:        "daily-brief",
			Instruction: "Brief me",
			Enabled:     true,
			Retry:       "safe",
			Version:     1,
		}); err != nil {
			t.Fatalf("seed routine: %v", err)
		}
		rID := runMid01
		if err := env.runs.Put(ctx, botsstore.Run{
			ID:             rID,
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: "01JCONV0000000000000000004",
			Status:         "running",
			Origin:         "routine",
			Fence:          1,
			StartedAt:      now,
		}); err != nil {
			t.Fatalf("seed run: %v", err)
		}
		if err := env.routineRuns.Put(ctx, routinesstore.RoutineRun{
			FireID:      "01JFIRE0000000000000000099",
			AccountID:   acctAcme,
			RoutineID:   rtnSafeID,
			TriggerID:   "01JTRIG0000000000000000002",
			RunID:       &rID,
			Status:      "running",
			ScheduledAt: now,
			CreatedAt:   now,
		}); err != nil {
			t.Fatalf("seed routine run: %v", err)
		}

		outcomes, err := env.interrupted.HandleLeaseFailover(ctx, placement.FailoverInterruptRequest{
			BotID:       botAtlas,
			NewDeviceID: devCompanion,
			NewFence:    2,
		})
		if err != nil {
			t.Fatalf("HandleLeaseFailover: %v", err)
		}
		if len(outcomes) != 1 {
			t.Fatalf("expected 1 interrupted outcome, got %d", len(outcomes))
		}
		o := outcomes[0]
		if o.Action != placement.ActionBlockedNoKey || o.KeyError == nil || o.KeyError.Code != placement.CodeNoKeyOnCompanion {
			t.Fatalf("expected ActionBlockedNoKey with no_key_on_companion KeyError, got %+v", o)
		}
		// No routine.fire command should have been dispatched.
		cmds := env.commands.List(acctAcme, devCompanion)
		for _, c := range cmds {
			if c.Type == placement.CommandTypeRoutineFire {
				t.Fatalf("routine.fire must not be dispatched when companion lacks required own-key escrow")
			}
		}
	})

	t.Run("with_opt_in_escrow_failover_succeeds_and_companion_decrypts_key", func(t *testing.T) {
		env := newTestEnv(t)
		env.seedAcmeDevicesAndComputers(t)
		compID := compCompanion
		env.seedBot(t, acctAcme, botAtlas, string(placement.PlacementHostWithFailover), &compID, anthropicModels)

		ctx := ports.WithAccount(context.Background(), acctAcme)
		secretKey := "sk-ant-api03-very-secret-test-key-987654321"

		meta, err := env.escrowSvc.StoreEscrow(ctx, placement.StoreEscrowRequest{
			DeviceID:  devCompanion,
			Provider:  "anthropic",
			Plaintext: secretKey,
			OptIn:     true,
			Actor:     userOwner,
		})
		if err != nil {
			t.Fatalf("StoreEscrow: %v", err)
		}
		if meta.Name != "provider:anthropic" || meta.DeviceID != devCompanion {
			t.Fatalf("unexpected EscrowMeta: %+v", meta)
		}

		storedRow, err := env.escrowSvc.GetProviderEscrow(ctx, devCompanion, "anthropic")
		if err != nil {
			t.Fatalf("GetProviderEscrow: %v", err)
		}

		if _, err := env.leaseMgr.Grant(ctx, botAtlas, devHost); err != nil {
			t.Fatalf("host Grant: %v", err)
		}
		env.clock.Advance(46 * time.Second)

		res, err := placement.CoordinateFailover(ctx, env.svc, env.leaseMgr, env.interrupted, env.escrowSvc, botAtlas)
		if err != nil {
			t.Fatalf("CoordinateFailover with escrow: %v", err)
		}
		if res.KeyReadiness == nil || !res.KeyReadiness.Ready {
			t.Fatalf("expected KeyReadiness.Ready=true with escrowed anthropic key, got %+v", res.KeyReadiness)
		}

		// Companion decrypts the stored escrow envelope using its Ed25519 private key.
		xPriv, err := placement.Ed25519PrivateKeyToX25519(env.compPriv)
		if err != nil {
			t.Fatalf("Ed25519PrivateKeyToX25519: %v", err)
		}
		opened, err := placement.OpenProviderKey(storedRow.Ciphertext, xPriv, acctAcme, devCompanion, "anthropic")
		if err != nil {
			t.Fatalf("OpenProviderKey: %v", err)
		}
		if opened != secretKey {
			t.Fatalf("decrypted key mismatch")
		}

		// Plaintext secret and ciphertext must NEVER appear in structured logs.
		logs := env.logBuf.String()
		if strings.Contains(logs, secretKey) || strings.Contains(logs, base64.StdEncoding.EncodeToString(storedRow.Ciphertext)) {
			t.Fatalf("secret or ciphertext leaked into logs!\n%s", logs)
		}
	})

	t.Run("managed_hugo_and_multi_provider_check", func(t *testing.T) {
		env := newTestEnv(t)
		env.seedAcmeDevicesAndComputers(t)
		ctx := ports.WithAccount(context.Background(), acctAcme)

		managedBot := botsstore.Bot{
			ID:        botAtlas,
			AccountID: acctAcme,
			Models:    botsstore.JSON(`{"main":{"engine":"hugo","model":"hugo/smart"},"fast":{"engine":"cloud","model":"cloud:fast"}}`),
		}
		check, err := env.escrowSvc.CheckFailoverKeys(ctx, managedBot, devCompanion)
		if err != nil || !check.Ready || len(check.MissingProviders) != 0 || len(check.ManagedProviders) == 0 {
			t.Fatalf("managed models CheckFailoverKeys = %+v, err=%v", check, err)
		}

		if _, err := env.escrowSvc.StoreEscrow(ctx, placement.StoreEscrowRequest{
			DeviceID:  devCompanion,
			Provider:  "openai",
			Plaintext: "sk-openai-test-key",
			OptIn:     true,
			Actor:     userOwner,
		}); err != nil {
			t.Fatalf("StoreEscrow openai: %v", err)
		}
		multiBot := botsstore.Bot{
			ID:        botBeta,
			AccountID: acctAcme,
			Models:    botsstore.JSON(`{"main":{"engine":"anthropic","model":"claude-sonnet-4-5"},"fast":{"engine":"openai","model":"gpt-5.4-mini"}}`),
		}
		check, err = env.escrowSvc.CheckFailoverKeys(ctx, multiBot, devCompanion)
		if !errors.Is(err, placement.ErrNoKeyOnCompanion) {
			t.Fatalf("multi-provider CheckFailoverKeys err = %v, want ErrNoKeyOnCompanion", err)
		}
		if len(check.MissingProviders) != 1 || check.MissingProviders[0] != "anthropic" {
			t.Fatalf("MissingProviders = %v, want [anthropic]", check.MissingProviders)
		}
		if len(check.EscrowedProviders) != 1 || check.EscrowedProviders[0] != "openai" {
			t.Fatalf("EscrowedProviders = %v, want [openai]", check.EscrowedProviders)
		}
	})
}

// TestAC3_PlacementsEscrowAndInterruptedSuite verifies AC-3 and every
// deliverable contract: all three placements, companion validation,
// setBotPlacement command applier, Casbin HTTP handler allow/deny, escrow
// cryptography (Ed25519 + X25519), opt-in enforcement, tenant isolation, and
// concurrent race safety.
func TestAC3_PlacementsEscrowAndInterruptedSuite(t *testing.T) {
	t.Run("placements_validation_and_transitions", func(t *testing.T) {
		env := newTestEnv(t)
		ctx := ports.WithAccount(context.Background(), acctAcme)
		now := env.clock.Now()

		env.seedBot(t, acctAcme, botAtlas, string(placement.PlacementHost), nil, "")

		if placement.DefaultPlacement(false) != placement.PlacementHost {
			t.Fatalf("DefaultPlacement(false) = %q, want host", placement.DefaultPlacement(false))
		}
		if placement.DefaultPlacement(true) != placement.PlacementHostWithFailover {
			t.Fatalf("DefaultPlacement(true) = %q, want host_with_failover", placement.DefaultPlacement(true))
		}
		if _, err := placement.ParsePlacement("cloud_only"); !errors.Is(err, placement.ErrInvalidPlacement) {
			t.Fatalf("ParsePlacement invalid = %v, want ErrInvalidPlacement", err)
		}

		// Companion and host_with_failover must fail when account has no companions.
		if _, err := env.svc.SetBotPlacement(ctx, placement.SetPlacementRequest{
			BotID:     botAtlas,
			Placement: placement.PlacementCompanion,
			Actor:     userOwner,
		}); !errors.Is(err, placement.ErrNoCompanionAvailable) {
			t.Fatalf("companion without companions = %v, want ErrNoCompanionAvailable", err)
		}
		if _, err := env.svc.SetBotPlacement(ctx, placement.SetPlacementRequest{
			BotID:     botAtlas,
			Placement: placement.PlacementHostWithFailover,
			Actor:     userOwner,
		}); !errors.Is(err, placement.ErrNoCompanionAvailable) {
			t.Fatalf("host_with_failover without companions = %v, want ErrNoCompanionAvailable", err)
		}

		// Seed host, companion, gone companion, revoked-device companion, and another tenant's companion.
		env.seedAcmeDevicesAndComputers(t)
		revokedAt := now.Add(-time.Minute)
		revPub, _, _ := ed25519.GenerateKey(rand.Reader)
		if err := env.devices.Put(ctx, devicesstore.Device{
			ID:         devRevoked,
			AccountID:  acctAcme,
			Kind:       devicesstore.DeviceKindCompanion,
			Name:       "revoked-box",
			PublicKey:  []byte(revPub),
			RevokedAt:  &revokedAt,
			CreatedAt:  now,
			LastSeenAt: &now,
		}); err != nil {
			t.Fatalf("seed revoked device: %v", err)
		}
		revDevID := devRevoked
		if err := env.computers.Put(ctx, computersstore.Computer{
			ID:        compGone,
			AccountID: acctAcme,
			Name:      "gone-box",
			Provider:  "fly",
			Size:      "m",
			Role:      "companion",
			State:     "gone",
			AlwaysOn:  true,
			DeviceID:  &revDevID,
			CreatedAt: now,
		}); err != nil {
			t.Fatalf("seed gone companion: %v", err)
		}
		otherCtx := ports.WithAccount(context.Background(), acctOther)
		otherDevID := devOther
		if err := env.computers.Put(otherCtx, computersstore.Computer{
			ID:        compOther,
			AccountID: acctOther,
			Name:      "other-tenant-box",
			Provider:  "fly",
			Size:      "m",
			Role:      "companion",
			State:     "running",
			AlwaysOn:  true,
			DeviceID:  &otherDevID,
			CreatedAt: now,
		}); err != nil {
			t.Fatalf("seed other tenant companion: %v", err)
		}

		// Specifying a host computer for companion placement fails with ErrInvalidCompanion.
		hostID := compHost
		if _, err := env.svc.SetBotPlacement(ctx, placement.SetPlacementRequest{
			BotID:      botAtlas,
			Placement:  placement.PlacementCompanion,
			ComputerID: &hostID,
			Actor:      userOwner,
		}); !errors.Is(err, placement.ErrInvalidCompanion) {
			t.Fatalf("host computer for companion placement = %v, want ErrInvalidCompanion", err)
		}

		// Specifying a gone/revoked companion fails with ErrInvalidCompanion.
		goneID := compGone
		if _, err := env.svc.SetBotPlacement(ctx, placement.SetPlacementRequest{
			BotID:      botAtlas,
			Placement:  placement.PlacementHostWithFailover,
			ComputerID: &goneID,
			Actor:      userOwner,
		}); !errors.Is(err, placement.ErrInvalidCompanion) {
			t.Fatalf("gone companion = %v, want ErrInvalidCompanion", err)
		}

		// Specifying another tenant's computer returns ErrNotFound (tenant isolation -> 404).
		otherCompID := compOther
		if _, err := env.svc.SetBotPlacement(ctx, placement.SetPlacementRequest{
			BotID:      botAtlas,
			Placement:  placement.PlacementCompanion,
			ComputerID: &otherCompID,
			Actor:      userOwner,
		}); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("cross-tenant computer = %v, want ErrNotFound", err)
		}

		// Transition 1: host -> host_with_failover (auto-selects active companion).
		res1, err := env.svc.SetBotPlacement(ctx, placement.SetPlacementRequest{
			BotID:     botAtlas,
			Placement: placement.PlacementHostWithFailover,
			Actor:     userOwner,
		})
		if err != nil {
			t.Fatalf("SetBotPlacement(host_with_failover): %v", err)
		}
		if res1.Placement != placement.PlacementHostWithFailover || res1.Companion == nil || res1.Companion.DeviceID != devCompanion || res1.Bot.Version != 2 {
			t.Fatalf("unexpected res1: %+v", res1)
		}
		if res1.Bot.ComputerID == nil || *res1.Bot.ComputerID != compCompanion {
			t.Fatalf("expected ComputerID=%q, got %v", compCompanion, res1.Bot.ComputerID)
		}

		// Transition 2: host_with_failover -> companion (pins lease to companion device).
		compID := compCompanion
		res2, err := env.svc.SetBotPlacement(ctx, placement.SetPlacementRequest{
			BotID:      botAtlas,
			Placement:  placement.PlacementCompanion,
			ComputerID: &compID,
			Actor:      userOwner,
		})
		if err != nil {
			t.Fatalf("SetBotPlacement(companion): %v", err)
		}
		if res2.Placement != placement.PlacementCompanion || res2.Bot.Version != 3 {
			t.Fatalf("unexpected res2: %+v", res2)
		}
		pinnedLease, err := env.leases.Get(ctx, botAtlas)
		if err != nil || pinnedLease.DeviceID != devCompanion || pinnedLease.Fence < 1 {
			t.Fatalf("expected lease pinned to companion, got lease=%+v err=%v", pinnedLease, err)
		}

		// Transition 3: companion -> host.
		res3, err := env.svc.SetBotPlacement(ctx, placement.SetPlacementRequest{
			BotID:     botAtlas,
			Placement: placement.PlacementHost,
			Actor:     userOwner,
		})
		if err != nil {
			t.Fatalf("SetBotPlacement(host): %v", err)
		}
		if res3.Placement != placement.PlacementHost || res3.Bot.Version != 4 {
			t.Fatalf("unexpected res3: %+v", res3)
		}
		if env.audit.Count() < 3 {
			t.Fatalf("expected >= 3 audit rows recorded, got %d", env.audit.Count())
		}

		// Fail-closed audit check: if audit recorder fails, placement mutation MUST NOT commit.
		env.audit.err = errors.New("audit disk full")
		_, err = env.svc.SetBotPlacement(ctx, placement.SetPlacementRequest{
			BotID:     botAtlas,
			Placement: placement.PlacementHostWithFailover,
			Actor:     userOwner,
		})
		if err == nil {
			t.Fatalf("expected error when audit fails")
		}
		afterAuditFail, _ := env.bots.Get(ctx, botAtlas)
		if afterAuditFail.Placement != string(placement.PlacementHost) || afterAuditFail.Version != 4 {
			t.Fatalf("mutation must not commit when audit fails: %+v", afterAuditFail)
		}
		env.audit.err = nil
	})

	t.Run("setBotPlacement_command_applier", func(t *testing.T) {
		env := newTestEnv(t)
		env.seedAcmeDevicesAndComputers(t)
		env.seedBot(t, acctAcme, botAtlas, string(placement.PlacementHost), nil, "")

		ctx := ports.WithAccount(context.Background(), acctAcme)

		payload, _ := json.Marshal(placement.SetPlacementCommandPayload{
			BotID:      botAtlas,
			Placement:  string(placement.PlacementHostWithFailover),
			ComputerID: compCompanion,
			Version:    2,
		})
		if _, err := env.svc.ApplySetBotPlacement(ctx, ports.Command{
			AccountID: acctAcme,
			Type:      placement.CommandTypeSetBotPlacement,
			Payload:   payload,
		}); err != nil {
			t.Fatalf("ApplySetBotPlacement: %v", err)
		}
		got, err := env.bots.Get(ctx, botAtlas)
		if err != nil || got.Placement != string(placement.PlacementHostWithFailover) || got.Version != 2 {
			t.Fatalf("bot after applier = %+v (err=%v)", got, err)
		}

		// Stale version command is skipped cleanly without error.
		stalePayload, _ := json.Marshal(placement.SetPlacementCommandPayload{
			BotID:     botAtlas,
			Placement: string(placement.PlacementHost),
			Version:   1,
		})
		if _, err := env.svc.ApplySetBotPlacement(ctx, ports.Command{
			AccountID: acctAcme,
			Type:      placement.CommandTypeSetBotPlacement,
			Payload:   stalePayload,
		}); err != nil {
			t.Fatalf("stale ApplySetBotPlacement should be no-op, got: %v", err)
		}
		got2, _ := env.bots.Get(ctx, botAtlas)
		if got2.Placement != string(placement.PlacementHostWithFailover) || got2.Version != 2 {
			t.Fatalf("stale command must not overwrite newer version: %+v", got2)
		}

		// Malformed payload rejected permanently via CommandResult.Rejected.
		badRes, err := env.svc.ApplySetBotPlacement(ctx, ports.Command{
			AccountID: acctAcme,
			Type:      placement.CommandTypeSetBotPlacement,
			Payload:   json.RawMessage(`{not-json`),
		})
		if err != nil || !badRes.Rejected || badRes.Reason != "invalid_payload" {
			t.Fatalf("malformed command res=%+v err=%v, want Rejected=true Reason=invalid_payload", badRes, err)
		}

		// Cross-tenant bot rejected permanently via CommandResult.Rejected.
		otherCtx := ports.WithAccount(context.Background(), acctOther)
		crossRes, err := env.svc.ApplySetBotPlacement(otherCtx, ports.Command{
			AccountID: acctOther,
			Type:      placement.CommandTypeSetBotPlacement,
			Payload:   payload,
		})
		if err != nil || !crossRes.Rejected || crossRes.Reason != "bot_not_found" {
			t.Fatalf("cross-tenant command res=%+v err=%v, want Rejected=true Reason=bot_not_found", crossRes, err)
		}
	})

	t.Run("escrow_crypto_ed25519_x25519_optin_and_tamper_resistance", func(t *testing.T) {
		env := newTestEnv(t)
		env.seedAcmeDevicesAndComputers(t)
		ctx := ports.WithAccount(context.Background(), acctAcme)

		// Opt-in enforcement: OptIn=false must be rejected.
		if _, err := env.escrowSvc.StoreEscrow(ctx, placement.StoreEscrowRequest{
			DeviceID:  devCompanion,
			Provider:  "anthropic",
			Plaintext: "sk-ant-never-store",
			OptIn:     false,
			Actor:     userOwner,
		}); !errors.Is(err, placement.ErrEscrowOptInRequired) {
			t.Fatalf("OptIn=false err = %v, want ErrEscrowOptInRequired", err)
		}

		// Non-companion device rejected.
		if _, err := env.escrowSvc.StoreEscrow(ctx, placement.StoreEscrowRequest{
			DeviceID:  devHost,
			Provider:  "anthropic",
			Plaintext: "sk-ant-wrong-device",
			OptIn:     true,
			Actor:     userOwner,
		}); !errors.Is(err, placement.ErrInvalidCompanion) {
			t.Fatalf("host device escrow err = %v, want ErrInvalidCompanion", err)
		}

		// Cross-tenant device returns ErrNotFound.
		otherCtx := ports.WithAccount(context.Background(), acctOther)
		if _, err := env.escrowSvc.StoreEscrow(otherCtx, placement.StoreEscrowRequest{
			DeviceID:  devCompanion,
			Provider:  "anthropic",
			Plaintext: "sk-ant-cross-tenant",
			OptIn:     true,
			Actor:     userOwner,
		}); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("cross-tenant escrow err = %v, want ErrNotFound", err)
		}

		// Raw X25519 round-trip.
		xPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
		if err != nil {
			t.Fatalf("generate X25519 key: %v", err)
		}
		secret := "sk-ant-x25519-roundtrip-secret-42"
		ct, err := placement.SealProviderKeyForX25519(secret, xPriv.PublicKey().Bytes(), acctAcme, devCompanion, "anthropic")
		if err != nil {
			t.Fatalf("SealProviderKeyForX25519: %v", err)
		}
		pt, err := placement.OpenProviderKey(ct, xPriv.Bytes(), acctAcme, devCompanion, "anthropic")
		if err != nil || pt != secret {
			t.Fatalf("OpenProviderKey(X25519) failed: err=%v match=%v", err, pt == secret)
		}

		// Wrong private key fails.
		wrongPriv, _ := ecdh.X25519().GenerateKey(rand.Reader)
		if _, err := placement.OpenProviderKey(ct, wrongPriv.Bytes(), acctAcme, devCompanion, "anthropic"); !errors.Is(err, placement.ErrEscrowDecryptFailed) {
			t.Fatalf("wrong key err = %v, want ErrEscrowDecryptFailed", err)
		}
		// Wrong AAD (account, device, provider) fails.
		if _, err := placement.OpenProviderKey(ct, xPriv.Bytes(), acctOther, devCompanion, "anthropic"); !errors.Is(err, placement.ErrEscrowDecryptFailed) {
			t.Fatalf("wrong account AAD err = %v, want ErrEscrowDecryptFailed", err)
		}
		if _, err := placement.OpenProviderKey(ct, xPriv.Bytes(), acctAcme, devHost, "anthropic"); !errors.Is(err, placement.ErrEscrowDecryptFailed) {
			t.Fatalf("wrong device AAD err = %v, want ErrEscrowDecryptFailed", err)
		}
		if _, err := placement.OpenProviderKey(ct, xPriv.Bytes(), acctAcme, devCompanion, "openai"); !errors.Is(err, placement.ErrEscrowDecryptFailed) {
			t.Fatalf("wrong provider AAD err = %v, want ErrEscrowDecryptFailed", err)
		}
		// Tampered ciphertext fails.
		tampered := append([]byte(nil), ct...)
		tampered[len(tampered)-1] ^= 0xff
		if _, err := placement.OpenProviderKey(tampered, xPriv.Bytes(), acctAcme, devCompanion, "anthropic"); !errors.Is(err, placement.ErrEscrowDecryptFailed) {
			t.Fatalf("tampered ciphertext err = %v, want ErrEscrowDecryptFailed", err)
		}

		// Store + List + Revoke round-trip.
		if _, err := env.escrowSvc.StoreEscrow(ctx, placement.StoreEscrowRequest{
			DeviceID:  devCompanion,
			Provider:  "anthropic",
			Plaintext: "sk-ant-revoke-test",
			OptIn:     true,
			Actor:     userOwner,
		}); err != nil {
			t.Fatalf("StoreEscrow: %v", err)
		}
		list, err := env.escrowSvc.ListEscrowForDevice(ctx, devCompanion)
		if err != nil || len(list) != 1 || list[0].Name != "provider:anthropic" {
			t.Fatalf("ListEscrowForDevice = %+v (err=%v)", list, err)
		}
		if err := env.escrowSvc.RevokeEscrow(ctx, devCompanion, "anthropic", userOwner); err != nil {
			t.Fatalf("RevokeEscrow: %v", err)
		}
		if _, err := env.escrowSvc.GetProviderEscrow(ctx, devCompanion, "anthropic"); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("GetProviderEscrow after revoke = %v, want ErrNotFound", err)
		}
	})

	t.Run("http_handler_casbin_allow_deny_idempotency_and_sqlite_store", func(t *testing.T) {
		ctx := context.Background()
		clock := fakes.NewFakeClock(time.Date(2026, 12, 12, 16, 0, 0, 0, time.UTC))
		dbPath := filepath.Join(t.TempDir(), "placement-http.db")
		runner, err := migrate.OpenBot(ctx, dbPath)
		if err != nil {
			t.Fatalf("migrate.OpenBot: %v", err)
		}
		if _, err := runner.Up(ctx); err != nil {
			_ = runner.Close()
			t.Fatalf("runner.Up: %v", err)
		}
		_ = runner.Close()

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
		sqlDB, err := coreSt.DB().DB()
		if err != nil {
			t.Fatalf("coreSt.DB().DB(): %v", err)
		}
		if err := devicesstore.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
			t.Fatalf("MigrateSQLiteCloudTables: %v", err)
		}

		botSt, err := botsstore.New(coreSt.DB(), botsstore.DialectSQLite, botsstore.WithClock(clock))
		if err != nil {
			t.Fatalf("botsstore.New: %v", err)
		}
		compSt, err := computersstore.NewStore(coreSt.DB(), computersstore.DialectSQLite)
		if err != nil {
			t.Fatalf("computersstore.NewStore: %v", err)
		}
		devSt, err := devicesstore.NewStore(coreSt.DB(), devicesstore.DialectSQLite, devicesstore.WithClock(clock))
		if err != nil {
			t.Fatalf("devicesstore.NewStore: %v", err)
		}
		appSt, err := approvalsstore.OpenGORM(coreSt.DB(), approvalsstore.WithClock(clock))
		if err != nil {
			t.Fatalf("approvalsstore.OpenGORM: %v", err)
		}

		now := clock.Now()
		for _, a := range []corestore.Account{
			{ID: acctAcme, Name: "Acme", Slug: "acme", PlanID: "pro", CreatedAt: now},
			{ID: acctOther, Name: "Other", Slug: "other", PlanID: "pro", CreatedAt: now},
		} {
			if err := coreSt.Accounts().Put(ctx, a); err != nil {
				t.Fatalf("seed account %s: %v", a.ID, err)
			}
		}
		acmeCtx := ports.WithAccount(ctx, acctAcme)
		pub, _, _ := ed25519.GenerateKey(rand.Reader)
		if err := devSt.Devices.Put(acmeCtx, devicesstore.Device{
			ID:         devCompanion,
			AccountID:  acctAcme,
			Kind:       devicesstore.DeviceKindCompanion,
			Name:       "acme-companion",
			PublicKey:  []byte(pub),
			CreatedAt:  now,
			LastSeenAt: &now,
		}); err != nil {
			t.Fatalf("seed sqlite companion device: %v", err)
		}
		devCompID := devCompanion
		if err := compSt.Computers().Put(acmeCtx, computersstore.Computer{
			ID:        compCompanion,
			AccountID: acctAcme,
			Name:      "acme-companion",
			Provider:  "fly",
			Size:      "m",
			Role:      "companion",
			State:     "running",
			AlwaysOn:  true,
			DeviceID:  &devCompID,
			CreatedAt: now,
		}); err != nil {
			t.Fatalf("seed sqlite companion computer: %v", err)
		}
		if err := botSt.Bots().Put(acmeCtx, botsstore.Bot{
			ID:           botAtlas,
			AccountID:    acctAcme,
			Name:         "Atlas",
			Instructions: "Be helpful.",
			Placement:    string(placement.PlacementHost),
			Models:       botsstore.JSON(`{"main":{"engine":"hugo","model":"hugo/smart"}}`),
			ApprovalMode: "ask",
			MemoryOn:     true,
			Version:      1,
			CreatedAt:    now,
		}); err != nil {
			t.Fatalf("seed sqlite bot: %v", err)
		}

		// Load real Casbin policy.csv and assign owner, member, viewer roles.
		if _, err := authzload.NewLoader(coreSt, nil).LoadDefault(ctx); err != nil {
			t.Fatalf("LoadDefault casbin policy: %v", err)
		}
		enf, err := enforcer.New(enforcer.Config{DB: coreSt.DB(), Clock: clock})
		if err != nil {
			t.Fatalf("enforcer.New: %v", err)
		}
		t.Cleanup(func() { _ = enf.Close(context.Background()) })
		for _, g := range []struct{ user, role string }{
			{userOwner, "owner"},
			{userMember, "member"},
			{userViewer, "viewer"},
		} {
			if _, err := enf.AddGroupingPolicy(ctx, enforcer.SubjectForUser(g.user), "role:"+g.role, enforcer.DomainForAccount(acctAcme)); err != nil {
				t.Fatalf("AddGroupingPolicy %s=%s: %v", g.user, g.role, err)
			}
		}

		cmdPort := lease.NewCommandAdapter(devSt.Commands)
		leaseMgr, err := lease.NewManager(lease.Config{
			Repo:     devSt.BotLeases,
			Tx:       devSt.Tx,
			Commands: cmdPort,
			Devices:  devSt.Devices,
			Clock:    clock,
		})
		if err != nil {
			t.Fatalf("lease.NewManager: %v", err)
		}
		svc, err := placement.NewService(placement.ServiceConfig{
			Bots:         botSt.Bots(),
			Computers:    compSt.Computers(),
			Devices:      devSt.Devices,
			Leases:       devSt.BotLeases,
			LeaseManager: leaseMgr,
			Commands:     cmdPort,
			Tx:           botSt,
			Audit:        placement.NewAuditChainRecorder(appSt.AuditChain()),
			Clock:        clock,
		})
		if err != nil {
			t.Fatalf("placement.NewService: %v", err)
		}

		h, err := placement.NewHandler(placement.HandlerConfig{Service: svc, Enforcer: enf})
		if err != nil {
			t.Fatalf("placement.NewHandler: %v", err)
		}
		router := chi.NewRouter()
		gen.HandlerFromMux(placement.WrapServer(gen.Unimplemented{}, h), router)

		doReq := func(principal *enforcer.Principal, botID, body, idemKey string) *httptest.ResponseRecorder {
			req := httptest.NewRequest(http.MethodPut, "/api/v1/bots/"+botID+"/placement", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			if idemKey != "" {
				req.Header.Set("Idempotency-Key", idemKey)
			}
			if principal != nil {
				req = req.WithContext(enforcer.WithPrincipal(ports.WithAccount(req.Context(), principal.AccountID), *principal))
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			return rec
		}

		// 1. Unauthenticated -> 401.
		rec := doReq(nil, botAtlas, `{"placement":"host_with_failover"}`, "")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated status = %d, want 401 (body=%s)", rec.Code, rec.Body.String())
		}

		// 2. Casbin DENY: viewer lacks bot:write -> 403.
		viewerP := &enforcer.Principal{Subject: enforcer.SubjectForUser(userViewer), AccountID: acctAcme}
		rec = doReq(viewerP, botAtlas, `{"placement":"host_with_failover"}`, "")
		if rec.Code != http.StatusForbidden {
			t.Fatalf("viewer status = %d, want 403 (body=%s)", rec.Code, rec.Body.String())
		}

		// 3. Casbin ALLOW: owner updates placement with Idempotency-Key -> 200 OK.
		ownerP := &enforcer.Principal{Subject: enforcer.SubjectForUser(userOwner), AccountID: acctAcme}
		rec = doReq(ownerP, botAtlas, `{"placement":"host_with_failover","computer_id":"`+compCompanion+`","version":1}`, "idem-place-001")
		if rec.Code != http.StatusOK {
			t.Fatalf("owner status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
		if rec.Header().Get("X-Hugo-Version") != buildinfo.FullVersion() {
			t.Fatalf("X-Hugo-Version = %q, want %q", rec.Header().Get("X-Hugo-Version"), buildinfo.FullVersion())
		}
		var respBody map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &respBody); err != nil {
			t.Fatalf("unmarshal 200 body: %v", err)
		}
		if respBody["placement"] != "host_with_failover" || respBody["computer_id"] != compCompanion {
			t.Fatalf("unexpected 200 body: %+v", respBody)
		}

		// 4. Idempotency replay with same key & body -> 200 OK, version stays 2.
		recReplay := doReq(ownerP, botAtlas, `{"placement":"host_with_failover","computer_id":"`+compCompanion+`","version":1}`, "idem-place-001")
		if recReplay.Code != http.StatusOK {
			t.Fatalf("idempotent replay status = %d, want 200", recReplay.Code)
		}
		var replayBody map[string]any
		_ = json.Unmarshal(recReplay.Body.Bytes(), &replayBody)
		if replayBody["version"].(float64) != 2 {
			t.Fatalf("idempotent replay incremented version: %+v", replayBody)
		}

		// 5. Idempotency conflict (same key, different payload) -> 409.
		recConflict := doReq(ownerP, botAtlas, `{"placement":"host"}`, "idem-place-001")
		if recConflict.Code != http.StatusConflict {
			t.Fatalf("idempotent conflict status = %d, want 409", recConflict.Code)
		}

		// 6. Casbin ALLOW: member updates placement to companion -> 200 OK.
		memberP := &enforcer.Principal{Subject: enforcer.SubjectForUser(userMember), AccountID: acctAcme}
		recMember := doReq(memberP, botAtlas, `{"placement":"companion","version":2}`, "")
		if recMember.Code != http.StatusOK {
			t.Fatalf("member status = %d, want 200 (body=%s)", recMember.Code, recMember.Body.String())
		}

		// 7. Optimistic concurrency stale version -> 409.
		recStale := doReq(ownerP, botAtlas, `{"placement":"host","version":1}`, "")
		if recStale.Code != http.StatusConflict {
			t.Fatalf("stale version status = %d, want 409 (body=%s)", recStale.Code, recStale.Body.String())
		}

		// 8. Invalid placement -> 422.
		recBad := doReq(ownerP, botAtlas, `{"placement":"mars"}`, "")
		if recBad.Code != http.StatusUnprocessableEntity {
			t.Fatalf("invalid placement status = %d, want 422 (body=%s)", recBad.Code, recBad.Body.String())
		}

		// 9. Cross-tenant bot -> 404 (other tenant owner cannot see acme's bot).
		if _, err := enf.AddGroupingPolicy(ctx, enforcer.SubjectForUser(userOwner), "role:owner", enforcer.DomainForAccount(acctOther)); err != nil {
			t.Fatalf("AddGroupingPolicy other owner: %v", err)
		}
		otherOwnerP := &enforcer.Principal{Subject: enforcer.SubjectForUser(userOwner), AccountID: acctOther}
		recOther := doReq(otherOwnerP, botAtlas, `{"placement":"host"}`, "")
		if recOther.Code != http.StatusNotFound {
			t.Fatalf("cross-tenant bot status = %d, want 404 (body=%s)", recOther.Code, recOther.Body.String())
		}

		// 10. Nil enforcer fails closed -> 503.
		nilEnfHandler, err := placement.NewHandler(placement.HandlerConfig{Service: svc})
		if err != nil {
			t.Fatalf("placement.NewHandler(nil enforcer): %v", err)
		}
		nilRouter := chi.NewRouter()
		gen.HandlerFromMux(placement.WrapServer(gen.Unimplemented{}, nilEnfHandler), nilRouter)
		reqNil := httptest.NewRequest(http.MethodPut, "/api/v1/bots/"+botAtlas+"/placement", strings.NewReader(`{"placement":"host"}`))
		reqNil = reqNil.WithContext(enforcer.WithPrincipal(ports.WithAccount(reqNil.Context(), acctAcme), *ownerP))
		recNil := httptest.NewRecorder()
		nilRouter.ServeHTTP(recNil, reqNil)
		if recNil.Code != http.StatusServiceUnavailable {
			t.Fatalf("nil enforcer status = %d, want 503", recNil.Code)
		}

		// 11. Verify SQLite audit hash chain is completely intact after all mutations.
		if err := appSt.AuditChain().Verify(acmeCtx, acctAcme); err != nil {
			t.Fatalf("AuditChain.Verify failed: %v", err)
		}
	})

	t.Run("concurrent_interrupt_run_idempotency_race_free", func(t *testing.T) {
		env := newTestEnv(t)
		env.seedAcmeDevicesAndComputers(t)
		compID := compCompanion
		env.seedBot(t, acctAcme, botAtlas, string(placement.PlacementHostWithFailover), &compID, "")

		ctx := ports.WithAccount(context.Background(), acctAcme)
		if err := env.runs.Put(ctx, botsstore.Run{
			ID:             runMid01,
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: "01JCONV0000000000000000005",
			Status:         "running",
			Origin:         "chat",
			Fence:          1,
			StartedAt:      env.clock.Now(),
		}); err != nil {
			t.Fatalf("seed run: %v", err)
		}

		const workers = 8
		var wg sync.WaitGroup
		errs := make(chan error, workers)
		approvalIDs := make(chan string, workers)
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				out, err := env.interrupted.InterruptRun(ctx, runMid01, 2, devCompanion, placement.ReasonStaleFence)
				if err != nil {
					errs <- err
					return
				}
				if out.RerunCard != nil {
					approvalIDs <- out.RerunCard.ID
				} else {
					approvalIDs <- ""
				}
			}()
		}
		wg.Wait()
		close(errs)
		close(approvalIDs)

		for err := range errs {
			t.Fatalf("concurrent InterruptRun error: %v", err)
		}
		var firstID string
		for id := range approvalIDs {
			if id == "" {
				t.Fatalf("expected non-empty RerunCard ID from every concurrent caller")
			}
			if firstID == "" {
				firstID = id
			} else if id != firstID {
				t.Fatalf("concurrent InterruptRun created divergent RerunCard IDs: %q vs %q", firstID, id)
			}
		}
		cards, err := env.approvals.List(ctx, ports.ListOpts{
			Filter: map[string]string{"run_id": runMid01, "kind": placement.ApprovalKindRerun},
		})
		if err != nil || len(cards.Items) != 1 {
			t.Fatalf("expected exactly 1 rerun card after %d concurrent calls, got %d (err=%v)", workers, len(cards.Items), err)
		}
	})
}

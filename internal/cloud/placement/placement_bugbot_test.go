package placement_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/cloud/lease"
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

// --- Fault-injection wrappers for Bugbot Round 1 regression tests ---

type flakyEscrowRepo struct {
	ports.KeyEscrowRepo[computersstore.KeyEscrow]
	mu      sync.Mutex
	listErr error
}

func (r *flakyEscrowRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[computersstore.KeyEscrow], error) {
	r.mu.Lock()
	err := r.listErr
	r.mu.Unlock()
	if err != nil {
		return ports.Page[computersstore.KeyEscrow]{}, err
	}
	return r.KeyEscrowRepo.List(ctx, opts)
}

type flakyCommandsPort struct {
	ports.Commands
	mu            sync.Mutex
	failCmdTypes  map[string]int
	failNextCalls int
	err           error
	enqueued      []ports.Command
}

func (c *flakyCommandsPort) Enqueue(ctx context.Context, deviceID, cmdType string, payload json.RawMessage) (ports.Command, error) {
	c.mu.Lock()
	if c.failNextCalls > 0 {
		c.failNextCalls--
		err := c.err
		c.mu.Unlock()
		return ports.Command{}, err
	}
	if n := c.failCmdTypes[cmdType]; n > 0 {
		c.failCmdTypes[cmdType] = n - 1
		err := c.err
		c.mu.Unlock()
		return ports.Command{}, err
	}
	c.mu.Unlock()

	cmd, err := c.Commands.Enqueue(ctx, deviceID, cmdType, payload)
	if err == nil {
		c.mu.Lock()
		c.enqueued = append(c.enqueued, cmd)
		c.mu.Unlock()
	}
	return cmd, err
}

func (c *flakyCommandsPort) Enqueued() []ports.Command {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]ports.Command(nil), c.enqueued...)
}

type racingVersionBotRepo struct {
	ports.BotRepo[botsstore.Bot]
	getCalls  atomic.Int32
	bumpOnNth int32
	failGetAt int32
	getErr    error
}

func (r *racingVersionBotRepo) Get(ctx context.Context, id string) (botsstore.Bot, error) {
	n := r.getCalls.Add(1)
	if r.failGetAt > 0 && n == r.failGetAt {
		return botsstore.Bot{}, r.getErr
	}
	b, err := r.BotRepo.Get(ctx, id)
	if err != nil {
		return botsstore.Bot{}, err
	}
	if r.bumpOnNth > 0 && n >= r.bumpOnNth {
		b.Version++
	}
	return b, nil
}

type trackingTx struct {
	inner ports.Tx
	depth atomic.Int32
}

func (t *trackingTx) InTx(ctx context.Context, fn func(context.Context) error) error {
	return t.inner.InTx(ctx, func(txCtx context.Context) error {
		t.depth.Add(1)
		defer t.depth.Add(-1)
		return fn(txCtx)
	})
}

type trackingAuditRecorder struct {
	inner         placement.AuditRecorder
	txs           []*trackingTx
	auditInsideTx atomic.Int32
	failErr       error
}

func (a *trackingAuditRecorder) Record(ctx context.Context, entry placement.AuditEntry) error {
	for _, tx := range a.txs {
		if tx != nil && tx.depth.Load() > 0 {
			a.auditInsideTx.Add(1)
		}
	}
	if a.failErr != nil {
		return a.failErr
	}
	return a.inner.Record(ctx, entry)
}

type failingGetApprovalRepo struct {
	ports.ApprovalRepo[approvalsstore.Approval]
	getErr   error
	putCalls atomic.Int32
}

func (r *failingGetApprovalRepo) Get(ctx context.Context, id string) (approvalsstore.Approval, error) {
	if r.getErr != nil {
		return approvalsstore.Approval{}, r.getErr
	}
	return r.ApprovalRepo.Get(ctx, id)
}

func (r *failingGetApprovalRepo) Put(ctx context.Context, item approvalsstore.Approval) error {
	r.putCalls.Add(1)
	return r.ApprovalRepo.Put(ctx, item)
}

// Finding 2 (HIGH): Duplicate escrow rows survive revocation and shadow rotated keys.
func TestBugbot2_EscrowDuplicateRowsDedupeRevokeAndListErr(t *testing.T) {
	t.Run("newest_first_reads_and_atomic_dedupe_on_store", func(t *testing.T) {
		env := newTestEnv(t)
		env.seedAcmeDevicesAndComputers(t)
		xPriv, err := placement.Ed25519PrivateKeyToX25519(env.compPriv)
		if err != nil {
			t.Fatalf("Ed25519PrivateKeyToX25519: %v", err)
		}

		ctx := ports.WithAccount(context.Background(), acctAcme)
		compID := compCompanion
		env.seedBot(t, acctAcme, botAtlas, string(placement.PlacementHostWithFailover), &compID,
			`{"main":{"engine":"anthropic","model":"anthropic/claude-sonnet"}}`)

		oldCT, err := placement.SealProviderKeyForEd25519("sk-ant-old-stale", env.compPub, acctAcme, devCompanion, "anthropic")
		if err != nil {
			t.Fatalf("SealProviderKeyForEd25519 old: %v", err)
		}
		newCT, err := placement.SealProviderKeyForEd25519("sk-ant-newer-rotated", env.compPub, acctAcme, devCompanion, "anthropic")
		if err != nil {
			t.Fatalf("SealProviderKeyForEd25519 new: %v", err)
		}

		// Pre-seed duplicate (account_id, device_id, name) rows directly in storage.
		olderID := "01JESCROW00000000000000001"
		newerID := "01JESCROW00000000000000009"
		for _, row := range []computersstore.KeyEscrow{
			{ID: olderID, AccountID: acctAcme, DeviceID: devCompanion, Name: placement.ProviderKeyPrefix + "anthropic", Ciphertext: oldCT},
			{ID: newerID, AccountID: acctAcme, DeviceID: devCompanion, Name: placement.ProviderKeyPrefix + "anthropic", Ciphertext: newCT},
		} {
			if err := env.escrows.Put(ctx, row); err != nil {
				t.Fatalf("seed duplicate escrow %s: %v", row.ID, err)
			}
		}

		// Reads MUST return the newest row (newest-first defense-in-depth).
		got, err := env.escrowSvc.GetProviderEscrow(ctx, devCompanion, "anthropic")
		if err != nil {
			t.Fatalf("GetProviderEscrow: %v", err)
		}
		if got.ID != newerID {
			t.Fatalf("GetProviderEscrow returned %s, want newest %s", got.ID, newerID)
		}
		plain, err := placement.OpenProviderKey(got.Ciphertext, xPriv, acctAcme, devCompanion, "anthropic")
		if err != nil || plain != "sk-ant-newer-rotated" {
			t.Fatalf("decrypted = %q (err=%v), want sk-ant-newer-rotated", plain, err)
		}

		// CheckFailoverKeys MUST also resolve the newest row.
		bot, err := env.bots.Get(ctx, botAtlas)
		if err != nil {
			t.Fatalf("bots.Get: %v", err)
		}
		ready, err := env.escrowSvc.CheckFailoverKeys(ctx, bot, devCompanion)
		if err != nil {
			t.Fatalf("CheckFailoverKeys: %v", err)
		}
		if len(ready.EscrowedRecords) != 1 || ready.EscrowedRecords[0].ID != newerID {
			t.Fatalf("CheckFailoverKeys returned %+v, want EscrowedRecords[0].ID=%s", ready.EscrowedRecords, newerID)
		}

		// StoreEscrow rotates key AND atomically deduplicates all matching rows inside tx.
		meta, err := env.escrowSvc.StoreEscrow(ctx, placement.StoreEscrowRequest{
			OptIn:     true,
			DeviceID:  devCompanion,
			Provider:  "anthropic",
			Plaintext: "sk-ant-rotated-v3",
			Actor:     userOwner,
		})
		if err != nil {
			t.Fatalf("StoreEscrow rotate+dedupe: %v", err)
		}
		if meta.ID != newerID {
			t.Fatalf("StoreEscrow reused ID=%s, want newest %s", meta.ID, newerID)
		}

		rows, err := env.escrowSvc.ListEscrowForDevice(ctx, devCompanion)
		if err != nil {
			t.Fatalf("ListEscrowForDevice: %v", err)
		}
		if len(rows) != 1 {
			t.Fatalf("expected strictly 1 deduplicated row after StoreEscrow, got %d: %+v", len(rows), rows)
		}
		plain3, err := placement.OpenProviderKey(rows[0].Ciphertext, xPriv, acctAcme, devCompanion, "anthropic")
		if err != nil || plain3 != "sk-ant-rotated-v3" {
			t.Fatalf("decrypted v3 = %q (err=%v), want sk-ant-rotated-v3", plain3, err)
		}
	})

	t.Run("revoke_deletes_all_duplicate_rows_atomically", func(t *testing.T) {
		env := newTestEnv(t)
		env.seedAcmeDevicesAndComputers(t)

		ctx := ports.WithAccount(context.Background(), acctAcme)
		ct, err := placement.SealProviderKeyForEd25519("sk-ant-dup", env.compPub, acctAcme, devCompanion, "anthropic")
		if err != nil {
			t.Fatalf("SealProviderKeyForEd25519: %v", err)
		}
		for _, id := range []string{
			"01JESCROW00000000000000011",
			"01JESCROW00000000000000015",
			"01JESCROW00000000000000019",
		} {
			if err := env.escrows.Put(ctx, computersstore.KeyEscrow{
				ID: id, AccountID: acctAcme, DeviceID: devCompanion,
				Name: placement.ProviderKeyPrefix + "anthropic", Ciphertext: ct,
			}); err != nil {
				t.Fatalf("seed dup %s: %v", id, err)
			}
		}

		if err := env.escrowSvc.RevokeEscrow(ctx, devCompanion, "anthropic", userOwner); err != nil {
			t.Fatalf("RevokeEscrow: %v", err)
		}
		if _, err := env.escrowSvc.GetProviderEscrow(ctx, devCompanion, "anthropic"); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("GetProviderEscrow after RevokeEscrow = %v, want ErrNotFound", err)
		}
		rows, err := env.escrowSvc.ListEscrowForDevice(ctx, devCompanion)
		if err != nil {
			t.Fatalf("ListEscrowForDevice: %v", err)
		}
		if len(rows) != 0 {
			t.Fatalf("expected 0 escrow rows after RevokeEscrow, got %d", len(rows))
		}
	})

	t.Run("store_propagates_list_error_and_never_inserts_duplicate", func(t *testing.T) {
		env := newTestEnv(t)
		env.seedAcmeDevicesAndComputers(t)

		ctx := ports.WithAccount(context.Background(), acctAcme)
		ct, err := placement.SealProviderKeyForEd25519("sk-ant-initial", env.compPub, acctAcme, devCompanion, "anthropic")
		if err != nil {
			t.Fatalf("SealProviderKeyForEd25519: %v", err)
		}
		if err := env.escrows.Put(ctx, computersstore.KeyEscrow{
			ID: "01JESCROW00000000000000021", AccountID: acctAcme, DeviceID: devCompanion,
			Name: placement.ProviderKeyPrefix + "anthropic", Ciphertext: ct,
		}); err != nil {
			t.Fatalf("seed initial escrow: %v", err)
		}

		sentinel := errors.New("transient escrow list error")
		flakyRepo := &flakyEscrowRepo{KeyEscrowRepo: env.escrows, listErr: sentinel}
		escrowSvc, err := placement.NewEscrowService(placement.EscrowConfig{
			Escrows: flakyRepo,
			Devices: env.devices,
			Tx:      env.tx,
			Audit:   env.audit,
			Clock:   env.clock,
		})
		if err != nil {
			t.Fatalf("NewEscrowService: %v", err)
		}

		_, err = escrowSvc.StoreEscrow(ctx, placement.StoreEscrowRequest{
			OptIn:     true,
			DeviceID:  devCompanion,
			Provider:  "anthropic",
			Plaintext: "sk-ant-second",
			Actor:     userOwner,
		})
		if !errors.Is(err, sentinel) {
			t.Fatalf("StoreEscrow err = %v, want %v", err, sentinel)
		}
		if env.audit.Count() != 0 {
			t.Fatalf("expected 0 allow audit rows when list fails, got %d", env.audit.Count())
		}

		// Verify underlying repo still contains strictly 1 row (no blind duplicate inserted).
		flakyRepo.mu.Lock()
		flakyRepo.listErr = nil
		flakyRepo.mu.Unlock()
		rows, err := env.escrowSvc.ListEscrowForDevice(ctx, devCompanion)
		if err != nil {
			t.Fatalf("ListEscrowForDevice: %v", err)
		}
		if len(rows) != 1 || rows[0].ID != "01JESCROW00000000000000021" {
			t.Fatalf("expected strictly 1 original row after list error, got %+v", rows)
		}
	})

	t.Run("concurrent_store_escrow_race_free_single_row", func(t *testing.T) {
		env := newTestEnv(t)
		env.seedAcmeDevicesAndComputers(t)
		xPriv, err := placement.Ed25519PrivateKeyToX25519(env.compPriv)
		if err != nil {
			t.Fatalf("Ed25519PrivateKeyToX25519: %v", err)
		}
		ctx := ports.WithAccount(context.Background(), acctAcme)

		const workers = 8
		var wg sync.WaitGroup
		errs := make(chan error, workers)
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				_, err := env.escrowSvc.StoreEscrow(ctx, placement.StoreEscrowRequest{
					OptIn:     true,
					DeviceID:  devCompanion,
					Provider:  "anthropic",
					Plaintext: fmt.Sprintf("sk-ant-worker-%d", idx),
					Actor:     userOwner,
				})
				if err != nil {
					errs <- err
				}
			}(i)
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("concurrent StoreEscrow error: %v", err)
		}

		rows, err := env.escrowSvc.ListEscrowForDevice(ctx, devCompanion)
		if err != nil {
			t.Fatalf("ListEscrowForDevice: %v", err)
		}
		if len(rows) != 1 {
			t.Fatalf("expected strictly 1 row after %d concurrent StoreEscrow calls, got %d", workers, len(rows))
		}
		plain, err := placement.OpenProviderKey(rows[0].Ciphertext, xPriv, acctAcme, devCompanion, "anthropic")
		if err != nil || !strings.HasPrefix(plain, "sk-ant-worker-") {
			t.Fatalf("unexpected decrypted key = %q (err=%v)", plain, err)
		}
	})
}

// Finding 3 (HIGH): SetBotPlacement must propagate Pin failures (never swallow),
// must not cache a broken half-pinned result, and must resume cleanly on retry.
func TestBugbot3_SetBotPlacementPropagatesPinFailureAndResumesOnRetry(t *testing.T) {
	env := newTestEnv(t)
	env.seedAcmeDevicesAndComputers(t)
	env.seedBot(t, acctAcme, botAtlas, string(placement.PlacementHost), nil, "")

	ctx := ports.WithAccount(context.Background(), acctAcme)
	pinErr := errors.New("injected pin activate enqueue failure")
	flakyCmds := &flakyCommandsPort{
		Commands:     env.commands,
		failCmdTypes: map[string]int{lease.CommandTypeBotActivate: 1},
		err:          pinErr,
	}

	leaseMgr, err := lease.NewManager(lease.Config{
		Repo:     env.leases,
		Tx:       env.tx,
		Commands: flakyCmds,
		Devices:  env.devices,
		Bus:      env.bus,
		Clock:    env.clock,
	})
	if err != nil {
		t.Fatalf("lease.NewManager: %v", err)
	}
	svc, err := placement.NewService(placement.ServiceConfig{
		Bots:         env.bots,
		Computers:    env.computers,
		Devices:      env.devices,
		Leases:       env.leases,
		LeaseManager: leaseMgr,
		Commands:     flakyCmds,
		Tx:           env.tx,
		Bus:          env.bus,
		Audit:        env.audit,
		Clock:        env.clock,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	baseVer := int64(1)
	req := placement.SetPlacementRequest{
		BotID:          botAtlas,
		Placement:      placement.PlacementCompanion,
		BaseVersion:    &baseVer,
		Actor:          userOwner,
		IdempotencyKey: "idem-pin-retry-001",
	}

	// Attempt 1: Pin fails -> SetBotPlacement MUST propagate pinErr.
	if _, err := svc.SetBotPlacement(ctx, req); !errors.Is(err, pinErr) {
		t.Fatalf("attempt 1 err = %v, want %v", err, pinErr)
	}
	if _, err := env.leases.Get(ctx, botAtlas); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected no lease persisted after failed Pin, got err=%v", err)
	}
	if len(flakyCmds.Enqueued()) != 0 {
		t.Fatalf("expected 0 enqueued commands after failed Pin, got %d", len(flakyCmds.Enqueued()))
	}

	// Attempt 2 (same Idempotency-Key + same BaseVersion): resumes Pin + Enqueue cleanly.
	res, err := svc.SetBotPlacement(ctx, req)
	if err != nil {
		t.Fatalf("attempt 2 retry err = %v, want nil", err)
	}
	if res.Replayed {
		t.Fatalf("attempt 2 should complete unfinished work (Replayed=false), got Replayed=true")
	}
	if res.LeaseTransition == nil || res.LeaseTransition.Lease.DeviceID != devCompanion {
		t.Fatalf("expected companion lease pinned on retry, got %+v", res.LeaseTransition)
	}
	if res.Command == nil || res.Command.DeviceID != devCompanion || res.Command.Type != placement.CommandTypeSetBotPlacement {
		t.Fatalf("expected bot.placement.set command routed to companion, got %+v", res.Command)
	}
	if env.audit.Count() != 1 {
		t.Fatalf("expected exactly 1 audit entry across retry, got %d", env.audit.Count())
	}

	// Attempt 3: completed result replays idempotently.
	replay, err := svc.SetBotPlacement(ctx, req)
	if err != nil {
		t.Fatalf("attempt 3 replay err = %v", err)
	}
	if !replay.Replayed || replay.LeaseTransition == nil || replay.Command == nil {
		t.Fatalf("attempt 3 expected full completed replay, got %+v", replay)
	}
}

// Finding 4 (MEDIUM): resolveCommandTargetDevice skips expired/released leases
// and routes PlacementCompanion commands to the active companion after Pin.
func TestBugbot4_ResolveCommandTargetDeviceSkipsExpiredAndReleasedLeases(t *testing.T) {
	t.Run("expired_lease_not_targeted", func(t *testing.T) {
		env := newTestEnv(t)
		env.seedAcmeDevicesAndComputers(t)
		env.seedBot(t, acctAcme, botAtlas, string(placement.PlacementHost), nil, "")

		ctx := ports.WithAccount(context.Background(), acctAcme)
		if _, err := env.leaseMgr.Grant(ctx, botAtlas, devHost); err != nil {
			t.Fatalf("leaseMgr.Grant: %v", err)
		}
		// Advance clock past TTL so host lease is expired.
		env.clock.Advance(2 * time.Minute)

		res, err := env.svc.SetBotPlacement(ctx, placement.SetPlacementRequest{
			BotID:     botAtlas,
			Placement: placement.PlacementHost,
			Actor:     userOwner,
		})
		if err != nil {
			t.Fatalf("SetBotPlacement: %v", err)
		}
		if res.Command != nil {
			t.Fatalf("expected no command routed to expired lease holder, got %+v", res.Command)
		}
	})

	t.Run("released_lease_not_targeted", func(t *testing.T) {
		env := newTestEnv(t)
		env.seedAcmeDevicesAndComputers(t)
		env.seedBot(t, acctAcme, botAtlas, string(placement.PlacementHost), nil, "")

		ctx := ports.WithAccount(context.Background(), acctAcme)
		grant, err := env.leaseMgr.Grant(ctx, botAtlas, devHost)
		if err != nil {
			t.Fatalf("leaseMgr.Grant: %v", err)
		}
		if err := env.leaseMgr.Release(ctx, botAtlas, devHost, grant.Lease.Fence); err != nil {
			t.Fatalf("leaseMgr.Release: %v", err)
		}

		res, err := env.svc.SetBotPlacement(ctx, placement.SetPlacementRequest{
			BotID:     botAtlas,
			Placement: placement.PlacementHost,
			Actor:     userOwner,
		})
		if err != nil {
			t.Fatalf("SetBotPlacement: %v", err)
		}
		if res.Command != nil {
			t.Fatalf("expected no command routed to released lease holder, got %+v", res.Command)
		}
	})

	t.Run("companion_placement_pins_first_and_routes_to_active_companion", func(t *testing.T) {
		env := newTestEnv(t)
		env.seedAcmeDevicesAndComputers(t)
		env.seedBot(t, acctAcme, botAtlas, string(placement.PlacementHost), nil, "")

		ctx := ports.WithAccount(context.Background(), acctAcme)
		flakyCmds := &flakyCommandsPort{Commands: env.commands}
		leaseMgr, err := lease.NewManager(lease.Config{
			Repo:     env.leases,
			Tx:       env.tx,
			Commands: flakyCmds,
			Devices:  env.devices,
			Bus:      env.bus,
			Clock:    env.clock,
		})
		if err != nil {
			t.Fatalf("lease.NewManager: %v", err)
		}
		svc, err := placement.NewService(placement.ServiceConfig{
			Bots:         env.bots,
			Computers:    env.computers,
			Devices:      env.devices,
			Leases:       env.leases,
			LeaseManager: leaseMgr,
			Commands:     flakyCmds,
			Tx:           env.tx,
			Bus:          env.bus,
			Audit:        env.audit,
			Clock:        env.clock,
		})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}

		// Active lease currently on devHost before switching to PlacementCompanion.
		if _, err := leaseMgr.Grant(ctx, botAtlas, devHost); err != nil {
			t.Fatalf("leaseMgr.Grant(devHost): %v", err)
		}

		res, err := svc.SetBotPlacement(ctx, placement.SetPlacementRequest{
			BotID:     botAtlas,
			Placement: placement.PlacementCompanion,
			Actor:     userOwner,
		})
		if err != nil {
			t.Fatalf("SetBotPlacement(companion): %v", err)
		}
		if res.LeaseTransition == nil || res.LeaseTransition.Lease.DeviceID != devCompanion {
			t.Fatalf("expected Pin to transfer lease to %s, got %+v", devCompanion, res.LeaseTransition)
		}
		if res.Command == nil || res.Command.DeviceID != devCompanion {
			t.Fatalf("expected bot.placement.set routed to active companion %s, got %+v", devCompanion, res.Command)
		}

		// Verify Pin's bot.activate happened BEFORE bot.placement.set.
		cmds := flakyCmds.Enqueued()
		activateIdx, placeIdx := -1, -1
		for i, c := range cmds {
			if c.DeviceID == devCompanion && c.Type == lease.CommandTypeBotActivate {
				activateIdx = i
			}
			if c.DeviceID == devCompanion && c.Type == placement.CommandTypeSetBotPlacement {
				placeIdx = i
			}
		}
		if activateIdx < 0 || placeIdx < 0 || activateIdx >= placeIdx {
			t.Fatalf("expected bot.activate before bot.placement.set on companion, got cmds=%+v", cmds)
		}
	})
}

// Finding 5 (MEDIUM): CAS conflict writes zero allow audit rows, and Enqueue failure
// allows clean retry with the same Idempotency-Key + BaseVersion.
func TestBugbot5_AtomicCASAuditAndEnqueueRetryIdempotency(t *testing.T) {
	t.Run("cas_conflict_writes_zero_allow_audit_rows", func(t *testing.T) {
		env := newTestEnv(t)
		env.seedAcmeDevicesAndComputers(t)
		env.seedBot(t, acctAcme, botAtlas, string(placement.PlacementHost), nil, "")

		ctx := ports.WithAccount(context.Background(), acctAcme)

		// 1. Stale BaseVersion fails pre-check with 0 audit rows.
		staleVer := int64(99)
		if _, err := env.svc.SetBotPlacement(ctx, placement.SetPlacementRequest{
			BotID:       botAtlas,
			Placement:   placement.PlacementHostWithFailover,
			BaseVersion: &staleVer,
			Actor:       userOwner,
		}); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("stale BaseVersion err = %v, want ErrConflict", err)
		}
		if env.audit.Count() != 0 {
			t.Fatalf("expected 0 allow audit rows on stale BaseVersion, got %d", env.audit.Count())
		}

		// 2. External concurrent version bump between initial Get (v1) and
		//    pre-audit fresh Get (v2) returns ErrConflict with 0 audit rows.
		racingBots := &racingVersionBotRepo{
			BotRepo:   env.bots,
			bumpOnNth: 2,
		}
		svc, err := placement.NewService(placement.ServiceConfig{
			Bots:         racingBots,
			Computers:    env.computers,
			Devices:      env.devices,
			Leases:       env.leases,
			LeaseManager: env.leaseMgr,
			Commands:     env.commands,
			Tx:           env.tx,
			Bus:          env.bus,
			Audit:        env.audit,
			Clock:        env.clock,
		})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}

		baseVer := int64(1)
		if _, err := svc.SetBotPlacement(ctx, placement.SetPlacementRequest{
			BotID:       botAtlas,
			Placement:   placement.PlacementHostWithFailover,
			BaseVersion: &baseVer,
			Actor:       userOwner,
		}); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("racing version bump err = %v, want ErrConflict", err)
		}
		if env.audit.Count() != 0 {
			t.Fatalf("expected 0 allow audit rows on pre-audit version conflict, got %d", env.audit.Count())
		}

		// 3. Concurrent callers racing with the same BaseVersion: strictly 1
		//    wins and writes 1 audit row; all others receive ErrConflict with 0 extra audits.
		const racers = 6
		var (
			wg        sync.WaitGroup
			wins      atomic.Int32
			conflicts atomic.Int32
		)
		for i := 0; i < racers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				v := int64(1)
				_, callErr := env.svc.SetBotPlacement(ctx, placement.SetPlacementRequest{
					BotID:       botAtlas,
					Placement:   placement.PlacementHostWithFailover,
					BaseVersion: &v,
					Actor:       userOwner,
				})
				switch {
				case callErr == nil:
					wins.Add(1)
				case errors.Is(callErr, ports.ErrConflict):
					conflicts.Add(1)
				default:
					t.Errorf("unexpected concurrent error: %v", callErr)
				}
			}()
		}
		wg.Wait()
		if wins.Load() != 1 || conflicts.Load() != racers-1 {
			t.Fatalf("concurrent CAS wins=%d conflicts=%d, want 1 and %d", wins.Load(), conflicts.Load(), racers-1)
		}
		if env.audit.Count() != 1 {
			t.Fatalf("expected strictly 1 allow audit row across %d racing callers, got %d", racers, env.audit.Count())
		}
	})

	t.Run("enqueue_failure_retry_with_same_idempotency_key_succeeds", func(t *testing.T) {
		env := newTestEnv(t)
		env.seedAcmeDevicesAndComputers(t)
		env.seedBot(t, acctAcme, botAtlas, string(placement.PlacementHost), nil, "")

		ctx := ports.WithAccount(context.Background(), acctAcme)
		if _, err := env.leaseMgr.Grant(ctx, botAtlas, devHost); err != nil {
			t.Fatalf("leaseMgr.Grant: %v", err)
		}

		enqErr := errors.New("transient command queue error")
		flakyCmds := &flakyCommandsPort{
			Commands:     env.commands,
			failCmdTypes: map[string]int{placement.CommandTypeSetBotPlacement: 1},
			err:          enqErr,
		}
		svc, err := placement.NewService(placement.ServiceConfig{
			Bots:         env.bots,
			Computers:    env.computers,
			Devices:      env.devices,
			Leases:       env.leases,
			LeaseManager: env.leaseMgr,
			Commands:     flakyCmds,
			Tx:           env.tx,
			Bus:          env.bus,
			Audit:        env.audit,
			Clock:        env.clock,
		})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}

		baseVer := int64(1)
		req := placement.SetPlacementRequest{
			BotID:          botAtlas,
			Placement:      placement.PlacementHostWithFailover,
			BaseVersion:    &baseVer,
			Actor:          userOwner,
			IdempotencyKey: "idem-enq-retry-001",
		}

		// Attempt 1: DB commits v2, Enqueue fails transiently.
		if _, err := svc.SetBotPlacement(ctx, req); !errors.Is(err, enqErr) {
			t.Fatalf("attempt 1 err = %v, want %v", err, enqErr)
		}
		if env.audit.Count() != 1 {
			t.Fatalf("expected 1 audit row after DB commit, got %d", env.audit.Count())
		}

		// Attempt 2: same Idempotency-Key + same BaseVersion MUST succeed (no ErrConflict)
		// and finish enqueuing bot.placement.set without duplicating the audit row.
		res, err := svc.SetBotPlacement(ctx, req)
		if err != nil {
			t.Fatalf("attempt 2 retry err = %v, want nil", err)
		}
		if res.Replayed {
			t.Fatalf("attempt 2 should report Replayed=false when completing enqueue")
		}
		if res.Bot.Version != 2 || res.Command == nil || res.Command.DeviceID != devHost {
			t.Fatalf("unexpected attempt 2 result: %+v", res)
		}
		if env.audit.Count() != 1 {
			t.Fatalf("expected still 1 audit row after retry, got %d", env.audit.Count())
		}

		// Reusing the same Idempotency-Key with a DIFFERENT payload still conflicts.
		diffReq := req
		diffReq.Placement = placement.PlacementHost
		if _, err := svc.SetBotPlacement(ctx, diffReq); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("different payload with same key err = %v, want ErrConflict", err)
		}
	})
}

// Finding 6 (MEDIUM): ApplySetBotPlacement preserves version jumps, clears ComputerID
// when empty, and does not re-invoke cloud SetBotPlacement side effects.
func TestBugbot6_ApplySetBotPlacementVersionJumpAndClearComputerID(t *testing.T) {
	env := newTestEnv(t)
	env.seedAcmeDevicesAndComputers(t)
	compID := compCompanion
	env.seedBot(t, acctAcme, botAtlas, string(placement.PlacementCompanion), &compID, "")

	ctx := ports.WithAccount(context.Background(), acctAcme)
	flakyCmds := &flakyCommandsPort{Commands: env.commands}
	svc, err := placement.NewService(placement.ServiceConfig{
		Bots:         env.bots,
		Computers:    env.computers,
		Devices:      env.devices,
		Leases:       env.leases,
		LeaseManager: env.leaseMgr,
		Commands:     flakyCmds,
		Tx:           env.tx,
		Bus:          env.bus,
		Audit:        env.audit,
		Clock:        env.clock,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	sub, err := env.bus.Subscribe(ctx, string(gen.EventTypeConfigChanged))
	if err != nil {
		t.Fatalf("bus.Subscribe: %v", err)
	}
	defer func() { _ = sub.Unsubscribe() }()

	// Jump v1 -> v5 and clear ComputerID ("").
	payloadBytes, err := json.Marshal(placement.SetPlacementCommandPayload{
		BotID:      botAtlas,
		Placement:  string(placement.PlacementHost),
		ComputerID: "",
		Version:    5,
	})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}

	res, err := svc.ApplySetBotPlacement(ctx, ports.Command{
		CSeq:      1,
		AccountID: acctAcme,
		DeviceID:  devHost,
		Type:      placement.CommandTypeSetBotPlacement,
		Payload:   payloadBytes,
	})
	if err != nil {
		t.Fatalf("ApplySetBotPlacement: %v", err)
	}
	if res.Rejected {
		t.Fatalf("ApplySetBotPlacement unexpectedly rejected: %s", res.Reason)
	}

	bot, err := env.bots.Get(ctx, botAtlas)
	if err != nil {
		t.Fatalf("bots.Get: %v", err)
	}
	if bot.Placement != string(placement.PlacementHost) {
		t.Fatalf("bot.Placement = %q, want %q", bot.Placement, placement.PlacementHost)
	}
	if bot.ComputerID != nil {
		t.Fatalf("bot.ComputerID = %q, want nil (cleared)", *bot.ComputerID)
	}
	if bot.Version != 5 {
		t.Fatalf("bot.Version = %d, want 5 (version jump preserved)", bot.Version)
	}
	if len(flakyCmds.Enqueued()) != 0 {
		t.Fatalf("ApplySetBotPlacement must not enqueue cloud commands, got %d", len(flakyCmds.Enqueued()))
	}
	if env.audit.Count() != 0 {
		t.Fatalf("ApplySetBotPlacement must not append cloud audit rows, got %d", env.audit.Count())
	}
	select {
	case msg := <-sub.Messages():
		t.Fatalf("ApplySetBotPlacement must not publish cloud config.changed event, got %s", string(msg.Payload))
	default:
	}

	// Stale replay (version 3 < 5) skips idempotently.
	staleBytes, _ := json.Marshal(placement.SetPlacementCommandPayload{
		BotID:      botAtlas,
		Placement:  string(placement.PlacementCompanion),
		ComputerID: compCompanion,
		Version:    3,
	})
	staleRes, err := svc.ApplySetBotPlacement(ctx, ports.Command{
		CSeq:      2,
		AccountID: acctAcme,
		DeviceID:  devHost,
		Type:      placement.CommandTypeSetBotPlacement,
		Payload:   staleBytes,
	})
	if err != nil || staleRes.Rejected {
		t.Fatalf("stale replay err=%v rejected=%v reason=%s", err, staleRes.Rejected, staleRes.Reason)
	}
	botAfterStale, _ := env.bots.Get(ctx, botAtlas)
	if botAfterStale.Version != 5 || botAfterStale.ComputerID != nil || botAfterStale.Placement != string(placement.PlacementHost) {
		t.Fatalf("stale replay mutated bot: %+v", botAfterStale)
	}

	// Local applier also applies companion placement without requiring cloud computer validation or Pin.
	compBytes, _ := json.Marshal(placement.SetPlacementCommandPayload{
		BotID:      botAtlas,
		Placement:  string(placement.PlacementCompanion),
		ComputerID: "01JCMPUNKNOWNLOCAL00000001",
		Version:    8,
	})
	compRes, err := svc.ApplySetBotPlacement(ctx, ports.Command{
		CSeq:      3,
		AccountID: acctAcme,
		DeviceID:  devHost,
		Type:      placement.CommandTypeSetBotPlacement,
		Payload:   compBytes,
	})
	if err != nil || compRes.Rejected {
		t.Fatalf("companion apply err=%v rejected=%v reason=%s", err, compRes.Rejected, compRes.Reason)
	}
	botAfterComp, _ := env.bots.Get(ctx, botAtlas)
	if botAfterComp.Version != 8 || botAfterComp.ComputerID == nil || *botAfterComp.ComputerID != "01JCMPUNKNOWNLOCAL00000001" {
		t.Fatalf("companion apply unexpected bot state: %+v", botAfterComp)
	}
}

// Finding 7 (MEDIUM): postRerunCard never overwrites answered cards (in ANY status)
// and propagates non-ErrNotFound lookup errors without calling Put.
func TestBugbot7_PostRerunCardNeverOverwritesAnsweredAndPropagatesGetError(t *testing.T) {
	t.Run("never_overwrites_existing_card_in_any_status", func(t *testing.T) {
		statuses := []struct {
			name   string
			status string
			answer string
		}{
			{name: "open", status: approvalsstore.ApprovalStatusOpen},
			{name: "answered_approved", status: approvalsstore.ApprovalStatusAnswered, answer: "allow_once"},
			{name: "answered_denied", status: approvalsstore.ApprovalStatusAnswered, answer: "deny"},
			{name: "expired", status: approvalsstore.ApprovalStatusExpired},
			{name: "cancelled", status: approvalsstore.ApprovalStatusCancelled},
			{name: "approved_literal", status: "approved"},
			{name: "denied_literal", status: "denied"},
		}
		for _, tc := range statuses {
			t.Run("status_"+tc.name, func(t *testing.T) {
				env := newTestEnv(t)
				env.seedAcmeDevicesAndComputers(t)
				compID := compCompanion
				env.seedBot(t, acctAcme, botAtlas, string(placement.PlacementHostWithFailover), &compID, "")

				ctx := ports.WithAccount(context.Background(), acctAcme)
				if err := env.runs.Put(ctx, botsstore.Run{
					ID:             runMid01,
					AccountID:      acctAcme,
					BotID:          botAtlas,
					ConversationID: "01JCONVBUGBOT7000000000001",
					Status:         "running",
					Origin:         "chat",
					Fence:          1,
					StartedAt:      env.clock.Now(),
				}); err != nil {
					t.Fatalf("seed run: %v", err)
				}

				first, err := env.interrupted.InterruptRun(ctx, runMid01, 2, devCompanion, placement.ReasonStaleFence)
				if err != nil || first.RerunCard == nil {
					t.Fatalf("first InterruptRun: out=%+v err=%v", first, err)
				}
				cardID := first.RerunCard.ID

				// Transition the persisted approval card to the target status.
				answered := *first.RerunCard
				answered.Status = tc.status
				answeredBy := userOwner
				answeredAt := env.clock.Now().Add(5 * time.Second)
				if tc.status != approvalsstore.ApprovalStatusOpen {
					answered.AnsweredBy = &answeredBy
					answered.AnsweredAt = &answeredAt
				}
				if tc.answer != "" {
					ans := tc.answer
					answered.Answer = &ans
				}
				if err := env.approvals.Put(ctx, answered); err != nil {
					t.Fatalf("update card status=%s: %v", tc.status, err)
				}

				// Redelivered interruption MUST return the existing card intact and NOT overwrite it.
				second, err := env.interrupted.InterruptRun(ctx, runMid01, 2, devCompanion, placement.ReasonStaleFence)
				if err != nil {
					t.Fatalf("second InterruptRun(status=%s): %v", tc.status, err)
				}
				if !second.DuplicateSuppressed {
					t.Fatalf("expected DuplicateSuppressed=true for existing status=%s card", tc.status)
				}
				if second.RerunCard == nil || second.RerunCard.ID != cardID || second.RerunCard.Status != tc.status {
					t.Fatalf("second InterruptRun card = %+v, want ID=%s Status=%s", second.RerunCard, cardID, tc.status)
				}

				stored, err := env.approvals.Get(ctx, cardID)
				if err != nil {
					t.Fatalf("approvals.Get(%s): %v", cardID, err)
				}
				if stored.Status != tc.status {
					t.Fatalf("stored card status was overwritten to %q, want %q", stored.Status, tc.status)
				}
				if tc.status != approvalsstore.ApprovalStatusOpen && (stored.AnsweredBy == nil || *stored.AnsweredBy != userOwner) {
					t.Fatalf("stored card AnsweredBy was lost: %+v", stored)
				}
				if tc.answer != "" && (stored.Answer == nil || *stored.Answer != tc.answer) {
					t.Fatalf("stored card Answer was lost: %+v", stored)
				}
			})
		}
	})

	t.Run("propagates_non_not_found_get_error_without_calling_put", func(t *testing.T) {
		env := newTestEnv(t)
		env.seedAcmeDevicesAndComputers(t)
		compID := compCompanion
		env.seedBot(t, acctAcme, botAtlas, string(placement.PlacementHostWithFailover), &compID, "")

		ctx := ports.WithAccount(context.Background(), acctAcme)
		if err := env.runs.Put(ctx, botsstore.Run{
			ID:             runMid02,
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: "01JCONVBUGBOT7000000000002",
			Status:         "running",
			Origin:         "chat",
			Fence:          1,
			StartedAt:      env.clock.Now(),
		}); err != nil {
			t.Fatalf("seed run: %v", err)
		}

		dbErr := errors.New("approvals store connection reset")
		failingApprovals := &failingGetApprovalRepo{
			ApprovalRepo: env.approvals,
			getErr:       dbErr,
		}
		intHandler, err := placement.NewInterruptedHandler(placement.InterruptedConfig{
			Bots:      env.bots,
			Runs:      env.runs,
			Approvals: failingApprovals,
			Leases:    env.leases,
			Commands:  env.commands,
			Escrow:    env.escrowSvc,
			Bus:       env.bus,
			Tx:        env.tx,
			Clock:     env.clock,
		})
		if err != nil {
			t.Fatalf("NewInterruptedHandler: %v", err)
		}

		_, err = intHandler.InterruptRun(ctx, runMid02, 2, devCompanion, placement.ReasonStaleFence)
		if !errors.Is(err, dbErr) {
			t.Fatalf("InterruptRun err = %v, want %v", err, dbErr)
		}
		if failingApprovals.putCalls.Load() != 0 {
			t.Fatalf("postRerunCard called Put %d times despite non-ErrNotFound Get error, want 0", failingApprovals.putCalls.Load())
		}
	})
}

// Bugbot Round 2 Finding 1 (MEDIUM): Delayed retry with an incomplete Idempotency-Key
// must check persisted bot version/placement before firing post-DB side effects so
// it never clobbers a newer placement mutation (e.g. switching back to PlacementHost).
func TestBugbotR2_1_SupersededIdempotencyRetryDoesNotClobberNewerPlacement(t *testing.T) {
	t.Run("superseded_after_pin_failure_does_not_clobber_newer_host_placement", func(t *testing.T) {
		env := newTestEnv(t)
		env.seedAcmeDevicesAndComputers(t)
		env.seedBot(t, acctAcme, botAtlas, string(placement.PlacementHost), nil, "")

		ctx := ports.WithAccount(context.Background(), acctAcme)
		pinErr := errors.New("transient pin error")
		flakyCmds := &flakyCommandsPort{
			Commands:     env.commands,
			failCmdTypes: map[string]int{lease.CommandTypeBotActivate: 1},
			err:          pinErr,
		}
		leaseMgr, err := lease.NewManager(lease.Config{
			Repo:     env.leases,
			Tx:       env.tx,
			Commands: flakyCmds,
			Devices:  env.devices,
			Bus:      env.bus,
			Clock:    env.clock,
		})
		if err != nil {
			t.Fatalf("lease.NewManager: %v", err)
		}
		svc, err := placement.NewService(placement.ServiceConfig{
			Bots:         env.bots,
			Computers:    env.computers,
			Devices:      env.devices,
			Leases:       env.leases,
			LeaseManager: leaseMgr,
			Commands:     flakyCmds,
			Tx:           env.tx,
			Bus:          env.bus,
			Audit:        env.audit,
			Clock:        env.clock,
		})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}

		// Step 1: Attempt 1 switches host -> companion (commits v2), then fails in Pin.
		v1 := int64(1)
		oldReq := placement.SetPlacementRequest{
			BotID:          botAtlas,
			Placement:      placement.PlacementCompanion,
			BaseVersion:    &v1,
			Actor:          userOwner,
			IdempotencyKey: "idem-superseded-companion",
		}
		if _, err := svc.SetBotPlacement(ctx, oldReq); !errors.Is(err, pinErr) {
			t.Fatalf("attempt 1 err = %v, want %v", err, pinErr)
		}

		// Step 2: Newer placement mutation advances v2 -> v3 back to PlacementHost.
		v2 := int64(2)
		emptyComp := ""
		newerRes, err := svc.SetBotPlacement(ctx, placement.SetPlacementRequest{
			BotID:          botAtlas,
			Placement:      placement.PlacementHost,
			ComputerID:     &emptyComp,
			BaseVersion:    &v2,
			Actor:          userOwner,
			IdempotencyKey: "idem-newer-host",
		})
		if err != nil {
			t.Fatalf("newer PlacementHost mutation err = %v", err)
		}
		if newerRes.Bot.Version != 3 || newerRes.Bot.Placement != string(placement.PlacementHost) {
			t.Fatalf("unexpected newer bot state: %+v", newerRes.Bot)
		}

		// Subscribe to config.changed and capture command count BEFORE delayed retry.
		cfgSub, err := env.bus.Subscribe(ctx, string(gen.EventTypeConfigChanged))
		if err != nil {
			t.Fatalf("bus.Subscribe: %v", err)
		}
		defer func() { _ = cfgSub.Unsubscribe() }()
		cmdsBefore := len(flakyCmds.Enqueued())

		// Step 3: Delayed retry of the old Idempotency-Key MUST NOT Pin companion,
		// MUST NOT enqueue stale bot.placement.set, and MUST NOT publish stale config.changed.
		retryRes, err := svc.SetBotPlacement(ctx, oldReq)
		if err != nil {
			t.Fatalf("delayed superseded retry err = %v, want nil", err)
		}
		if !retryRes.Replayed {
			t.Fatalf("expected Replayed=true on superseded idempotency retry")
		}
		if retryRes.Bot.Version != 2 {
			t.Fatalf("expected idempotent replay of v2 entry, got v%d", retryRes.Bot.Version)
		}

		// Persisted bot MUST still be v3 (PlacementHost) with nil ComputerID.
		gotBot, err := env.bots.Get(ctx, botAtlas)
		if err != nil {
			t.Fatalf("bots.Get: %v", err)
		}
		if gotBot.Version != 3 || gotBot.Placement != string(placement.PlacementHost) || gotBot.ComputerID != nil {
			t.Fatalf("newer PlacementHost was clobbered: %+v", gotBot)
		}

		// Companion lease MUST NOT have been forcibly pinned.
		if l, lErr := env.leases.Get(ctx, botAtlas); !errors.Is(lErr, ports.ErrNotFound) {
			t.Fatalf("expected no lease pinned by stale retry, got lease=%+v err=%v", l, lErr)
		}

		// Zero new commands enqueued and zero config.changed events published.
		if len(flakyCmds.Enqueued()) != cmdsBefore {
			t.Fatalf("superseded retry enqueued %d stale commands: %+v", len(flakyCmds.Enqueued())-cmdsBefore, flakyCmds.Enqueued()[cmdsBefore:])
		}
		select {
		case msg := <-cfgSub.Messages():
			t.Fatalf("superseded retry published stale config.changed event: %s", string(msg.Payload))
		default:
		}

		// Subsequent retry of the old key stays idempotent with zero side effects.
		retryRes2, err := svc.SetBotPlacement(ctx, oldReq)
		if err != nil || !retryRes2.Replayed {
			t.Fatalf("subsequent retry err=%v replayed=%v, want nil/true", err, retryRes2.Replayed)
		}
		if len(flakyCmds.Enqueued()) != cmdsBefore {
			t.Fatalf("subsequent retry enqueued unexpected commands")
		}
	})

	t.Run("superseded_after_enqueue_failure_skips_stale_command", func(t *testing.T) {
		env := newTestEnv(t)
		env.seedAcmeDevicesAndComputers(t)
		env.seedBot(t, acctAcme, botAtlas, string(placement.PlacementHost), nil, "")

		ctx := ports.WithAccount(context.Background(), acctAcme)
		if _, err := env.leaseMgr.Grant(ctx, botAtlas, devHost); err != nil {
			t.Fatalf("leaseMgr.Grant: %v", err)
		}

		enqErr := errors.New("transient enqueue error")
		flakyCmds := &flakyCommandsPort{
			Commands:     env.commands,
			failCmdTypes: map[string]int{placement.CommandTypeSetBotPlacement: 1},
			err:          enqErr,
		}
		svc, err := placement.NewService(placement.ServiceConfig{
			Bots:         env.bots,
			Computers:    env.computers,
			Devices:      env.devices,
			Leases:       env.leases,
			LeaseManager: env.leaseMgr,
			Commands:     flakyCmds,
			Tx:           env.tx,
			Bus:          env.bus,
			Audit:        env.audit,
			Clock:        env.clock,
		})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}

		v1 := int64(1)
		oldReq := placement.SetPlacementRequest{
			BotID:          botAtlas,
			Placement:      placement.PlacementHostWithFailover,
			BaseVersion:    &v1,
			Actor:          userOwner,
			IdempotencyKey: "idem-superseded-enq",
		}
		if _, err := svc.SetBotPlacement(ctx, oldReq); !errors.Is(err, enqErr) {
			t.Fatalf("attempt 1 err = %v, want %v", err, enqErr)
		}

		// Superseding mutation switches back to PlacementHost (v3) and enqueues v3 command.
		v2 := int64(2)
		if _, err := svc.SetBotPlacement(ctx, placement.SetPlacementRequest{
			BotID:          botAtlas,
			Placement:      placement.PlacementHost,
			BaseVersion:    &v2,
			Actor:          userOwner,
			IdempotencyKey: "idem-newer-host-2",
		}); err != nil {
			t.Fatalf("newer PlacementHost err = %v", err)
		}

		cmdsBefore := len(flakyCmds.Enqueued())
		res, err := svc.SetBotPlacement(ctx, oldReq)
		if err != nil || !res.Replayed {
			t.Fatalf("superseded enqueue retry err=%v replayed=%v, want nil/true", err, res.Replayed)
		}
		if len(flakyCmds.Enqueued()) != cmdsBefore {
			t.Fatalf("superseded retry enqueued stale bot.placement.set command: %+v", flakyCmds.Enqueued()[cmdsBefore:])
		}
		gotBot, _ := env.bots.Get(ctx, botAtlas)
		if gotBot.Version != 3 || gotBot.Placement != string(placement.PlacementHost) {
			t.Fatalf("expected bot to remain v3 host, got %+v", gotBot)
		}
	})

	t.Run("resumed_retry_propagates_bot_lookup_error", func(t *testing.T) {
		env := newTestEnv(t)
		env.seedAcmeDevicesAndComputers(t)
		env.seedBot(t, acctAcme, botAtlas, string(placement.PlacementHost), nil, "")

		ctx := ports.WithAccount(context.Background(), acctAcme)
		pinErr := errors.New("pin failed first")
		flakyCmds := &flakyCommandsPort{
			Commands:     env.commands,
			failCmdTypes: map[string]int{lease.CommandTypeBotActivate: 1},
			err:          pinErr,
		}
		leaseMgr, err := lease.NewManager(lease.Config{
			Repo:     env.leases,
			Tx:       env.tx,
			Commands: flakyCmds,
			Devices:  env.devices,
			Bus:      env.bus,
			Clock:    env.clock,
		})
		if err != nil {
			t.Fatalf("lease.NewManager: %v", err)
		}
		getErr := errors.New("transient bot lookup failure")
		// Attempt 1 calls bots.Get twice (initial load + pre-audit re-check);
		// Attempt 2 (resumed) makes the 3rd Get call -> fail it!
		racingBots := &racingVersionBotRepo{
			BotRepo:   env.bots,
			failGetAt: 3,
			getErr:    getErr,
		}
		svc, err := placement.NewService(placement.ServiceConfig{
			Bots:         racingBots,
			Computers:    env.computers,
			Devices:      env.devices,
			Leases:       env.leases,
			LeaseManager: leaseMgr,
			Commands:     flakyCmds,
			Tx:           env.tx,
			Bus:          env.bus,
			Audit:        env.audit,
			Clock:        env.clock,
		})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}

		v1 := int64(1)
		req := placement.SetPlacementRequest{
			BotID:          botAtlas,
			Placement:      placement.PlacementCompanion,
			BaseVersion:    &v1,
			Actor:          userOwner,
			IdempotencyKey: "idem-lookup-err",
		}
		if _, err := svc.SetBotPlacement(ctx, req); !errors.Is(err, pinErr) {
			t.Fatalf("attempt 1 err = %v, want %v", err, pinErr)
		}
		if _, err := svc.SetBotPlacement(ctx, req); !errors.Is(err, getErr) {
			t.Fatalf("attempt 2 resumed lookup err = %v, want %v", err, getErr)
		}
		if len(flakyCmds.Enqueued()) != 0 {
			t.Fatalf("resumed lookup failure must not fire Pin/Enqueue, got %d commands", len(flakyCmds.Enqueued()))
		}
	})
}

// Bugbot Round 2 Finding 2 (MEDIUM): Never invoke AuditRecorder.Record inside an open
// s.runInTx connection; prove SetBotPlacement, StoreEscrow, and RevokeEscrow with
// wrapped ports.Tx + real AuditChainRecorder never deadlock a MaxOpenConns(1) SQLite DB.
func TestBugbotR2_2_NoNestedAuditTxOnBoundedSingleConnSQLite(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 20, 30, 0, 0, time.UTC))
	dbPath := filepath.Join(t.TempDir(), "bounded-single-conn.db")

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
	// Strictly bound the SQL pool to 1 open connection so any nested multi-store
	// transaction (AuditChainRecorder.Record inside botStore.InTx / compStore.InTx)
	// would immediately deadlock!
	sqlDB.SetMaxOpenConns(1)
	if err := devicesstore.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("MigrateSQLiteCloudTables: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS key_escrow (
			id TEXT PRIMARY KEY,
			account_id TEXT NOT NULL,
			device_id TEXT NOT NULL REFERENCES devices(id),
			name TEXT NOT NULL,
			ciphertext BLOB NOT NULL
		);
	`); err != nil {
		t.Fatalf("create key_escrow table: %v", err)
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

	now := clk.Now()
	if err := coreSt.Accounts().Put(ctx, corestore.Account{
		ID: acctAcme, Name: "Acme Bounded", Slug: "acme-bounded", PlanID: "pro", CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed account: %v", err)
	}

	acmeCtx := ports.WithAccount(ctx, acctAcme)
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	if err := devSt.Devices.Put(acmeCtx, devicesstore.Device{
		ID: devCompanion, AccountID: acctAcme, Kind: devicesstore.DeviceKindCompanion,
		Name: "bounded-companion", PublicKey: []byte(pub), CreatedAt: now, LastSeenAt: &now,
	}); err != nil {
		t.Fatalf("seed device: %v", err)
	}
	devCompID := devCompanion
	if err := compSt.Computers().Put(acmeCtx, computersstore.Computer{
		ID: compCompanion, AccountID: acctAcme, Name: "bounded-companion",
		Provider: "fly", Size: "m", Role: "companion", State: "running",
		AlwaysOn: true, DeviceID: &devCompID, CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed computer: %v", err)
	}
	if err := botSt.Bots().Put(acmeCtx, botsstore.Bot{
		ID: botAtlas, AccountID: acctAcme, Name: "Atlas", Instructions: "Be helpful.",
		Placement:    string(placement.PlacementHost),
		Models:       botsstore.JSON(`{"main":{"engine":"anthropic","model":"anthropic/claude-sonnet"}}`),
		ApprovalMode: "ask", MemoryOn: true, Version: 1, CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}

	// Wrap BOTH Tx handles and AuditChainRecorder so no concrete-type / dialect
	// escape hatch could mask a nested transaction, and verify audit never runs
	// inside any open s.runInTx.
	botTx := &trackingTx{inner: botSt}
	compTx := &trackingTx{inner: compSt}
	auditRec := &trackingAuditRecorder{
		inner: placement.NewAuditChainRecorder(appSt.AuditChain()),
		txs:   []*trackingTx{botTx, compTx},
	}

	cmdPort := lease.NewCommandAdapter(devSt.Commands)
	leaseMgr, err := lease.NewManager(lease.Config{
		Repo: devSt.BotLeases, Tx: devSt.Tx, Commands: cmdPort, Devices: devSt.Devices, Clock: clk,
	})
	if err != nil {
		t.Fatalf("lease.NewManager: %v", err)
	}
	svc, err := placement.NewService(placement.ServiceConfig{
		Bots: botSt.Bots(), Computers: compSt.Computers(), Devices: devSt.Devices,
		Leases: devSt.BotLeases, LeaseManager: leaseMgr, Commands: cmdPort,
		Tx: botTx, Audit: auditRec, Clock: clk,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	escrowSvc, err := placement.NewEscrowService(placement.EscrowConfig{
		Escrows: compSt.KeyEscrows(), Devices: devSt.Devices, Tx: compTx, Audit: auditRec, Clock: clk,
	})
	if err != nil {
		t.Fatalf("NewEscrowService: %v", err)
	}

	// 1. SetBotPlacement across transitions with wrapped Tx + AuditChainRecorder on MaxOpenConns(1).
	v1 := int64(1)
	res1, err := svc.SetBotPlacement(acmeCtx, placement.SetPlacementRequest{
		BotID: botAtlas, Placement: placement.PlacementHostWithFailover, BaseVersion: &v1, Actor: userOwner,
	})
	if err != nil || res1.Bot.Version != 2 {
		t.Fatalf("SetBotPlacement(host_with_failover) res=%+v err=%v", res1, err)
	}
	v2 := int64(2)
	res2, err := svc.SetBotPlacement(acmeCtx, placement.SetPlacementRequest{
		BotID: botAtlas, Placement: placement.PlacementCompanion, BaseVersion: &v2, Actor: userOwner,
	})
	if err != nil || res2.Bot.Version != 3 {
		t.Fatalf("SetBotPlacement(companion) res=%+v err=%v", res2, err)
	}

	// 2. StoreEscrow (create + rotate) and RevokeEscrow with wrapped Tx + AuditChainRecorder on MaxOpenConns(1).
	if _, err := escrowSvc.StoreEscrow(acmeCtx, placement.StoreEscrowRequest{
		OptIn: true, DeviceID: devCompanion, Provider: "anthropic", Plaintext: "sk-ant-bounded-1", Actor: userOwner,
	}); err != nil {
		t.Fatalf("StoreEscrow(create): %v", err)
	}
	if _, err := escrowSvc.StoreEscrow(acmeCtx, placement.StoreEscrowRequest{
		OptIn: true, DeviceID: devCompanion, Provider: "anthropic", Plaintext: "sk-ant-bounded-2", Actor: userOwner,
	}); err != nil {
		t.Fatalf("StoreEscrow(rotate): %v", err)
	}
	if err := escrowSvc.RevokeEscrow(acmeCtx, devCompanion, "anthropic", userOwner); err != nil {
		t.Fatalf("RevokeEscrow: %v", err)
	}

	// 3. Fail-closed audit check: failing AuditRecorder must block both SetBotPlacement and StoreEscrow before mutating state.
	auditRec.failErr = errors.New("audit store unavailable")
	v3 := int64(3)
	if _, err := svc.SetBotPlacement(acmeCtx, placement.SetPlacementRequest{
		BotID: botAtlas, Placement: placement.PlacementHost, BaseVersion: &v3, Actor: userOwner,
	}); !errors.Is(err, placement.ErrAuditUnavailable) {
		t.Fatalf("SetBotPlacement with failing audit err = %v, want ErrAuditUnavailable", err)
	}
	botAfterFail, err := botSt.Bots().Get(acmeCtx, botAtlas)
	if err != nil || botAfterFail.Version != 3 || botAfterFail.Placement != string(placement.PlacementCompanion) {
		t.Fatalf("failing audit mutated bot: %+v (err=%v)", botAfterFail, err)
	}
	if _, err := escrowSvc.StoreEscrow(acmeCtx, placement.StoreEscrowRequest{
		OptIn: true, DeviceID: devCompanion, Provider: "anthropic", Plaintext: "sk-ant-blocked", Actor: userOwner,
	}); !errors.Is(err, placement.ErrAuditUnavailable) {
		t.Fatalf("StoreEscrow with failing audit err = %v, want ErrAuditUnavailable", err)
	}
	if _, err := escrowSvc.GetProviderEscrow(acmeCtx, devCompanion, "anthropic"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("failing audit mutated escrow: err=%v, want ErrNotFound", err)
	}
	auditRec.failErr = nil

	// 4. Assert audit was NEVER invoked while any outer s.runInTx held a connection,
	//    and the entire persisted audit hash chain verifies cleanly.
	if got := auditRec.auditInsideTx.Load(); got != 0 {
		t.Fatalf("AuditRecorder.Record was invoked inside an open s.runInTx %d times, want 0", got)
	}
	if err := appSt.AuditChain().Verify(acmeCtx, acctAcme); err != nil {
		t.Fatalf("AuditChain.Verify failed: %v", err)
	}
}

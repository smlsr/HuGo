package placement_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	"github.com/hugo-ai/hugo/pkg/ports"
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

type conflictVersionedBotRepo struct {
	ports.BotRepo[botsstore.Bot]
	putIfVersionErr error
}

func (r *conflictVersionedBotRepo) PutIfVersion(ctx context.Context, bot botsstore.Bot, expectedVersion int64) error {
	if r.putIfVersionErr != nil {
		return r.putIfVersionErr
	}
	return r.BotRepo.Put(ctx, bot)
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

		// Inject a racing PutIfVersion ErrConflict after Get returns v1.
		conflictBots := &conflictVersionedBotRepo{
			BotRepo:         env.bots,
			putIfVersionErr: ports.ErrConflict,
		}
		svc, err := placement.NewService(placement.ServiceConfig{
			Bots:         conflictBots,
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
		_, err = svc.SetBotPlacement(ctx, placement.SetPlacementRequest{
			BotID:       botAtlas,
			Placement:   placement.PlacementHostWithFailover,
			BaseVersion: &baseVer,
			Actor:       userOwner,
		})
		if !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("expected ports.ErrConflict, got %v", err)
		}
		if env.audit.Count() != 0 {
			t.Fatalf("expected 0 allow audit rows on CAS conflict, got %d", env.audit.Count())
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

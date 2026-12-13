package failover_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/cloud/lease"
	"github.com/hugo-ai/hugo/internal/cloud/placement"
	syncingest "github.com/hugo-ai/hugo/internal/sync/ingest"
	"github.com/hugo-ai/hugo/internal/telemetry"
)

// TestFailoverHandback_HostReturnsDoesNotGrabLeaseUntilRelease verifies
// VER-E2E-FAILOVER Deliverable 2 (`tests/e2e/failover/handback_test.go`):
//   - After host kill and companion takeover at fence=2, the host reconnects
//     its tunnel and attempts to reclaim or renew the writer lease.
//   - Every unsolicited host grab/renew/release/validate attempt is refused
//     while the companion holds the unexpired lease (`ErrLeaseHeld` /
//     `ErrStaleFence`), traffic continues routing exclusively to the companion,
//     and `hugo.lease.takeovers` does not increment.
//   - Only after the companion explicitly calls `Release(fence=2)` does the
//     returning host acquire strictly monotonic `fence=3` (`reason="release"`),
//     resume serving messages over its reconnected tunnel, and fence out the
//     companion's superseded `fence=2`.
func TestFailoverHandback_HostReturnsDoesNotGrabLeaseUntilRelease(t *testing.T) {
	c := newFailoverCluster(t)

	hostFence, _ := startHostConversationAndInFlightRun(t, c)
	outcome, _ := runFailoverToCompanion(t, c)
	compFence := outcome.LeaseTransition.Lease.Fence
	if compFence != hostFence+1 {
		t.Fatalf("companion fence = %d, want %d", compFence, hostFence+1)
	}

	// Companion renews its lease on the 15 s renewal cadence.
	c.clock.Advance(lease.DefaultRenewInterval)
	renewed, err := c.leaseMgr.Renew(c.ctx, atlasBotID, companionDeviceID, compFence)
	if err != nil {
		t.Fatalf("companion Renew(fence=%d): %v", compFence, err)
	}
	if renewed.DeviceID != companionDeviceID || renewed.Fence != compFence {
		t.Fatalf("renewed lease = (%q, %d), want (%q, %d)",
			renewed.DeviceID, renewed.Fence, companionDeviceID, compFence)
	}

	// Host comes back online and reconnects its WebSocket + yamux tunnel.
	c.connectHost()

	// 1. Returning host MUST NOT grab the active lease back.
	_, err = c.leaseMgr.Grant(c.ctx, atlasBotID, hostDeviceID)
	if !errors.Is(err, lease.ErrLeaseHeld) {
		t.Fatalf("returning host Grant err = %v, want ErrLeaseHeld", err)
	}
	var heldErr *lease.LeaseHeldError
	if !errors.As(err, &heldErr) {
		t.Fatalf("expected *lease.LeaseHeldError, got %T (%v)", err, err)
	}
	if heldErr.HolderDeviceID != companionDeviceID || heldErr.Fence != compFence {
		t.Fatalf("LeaseHeldError = (holder=%q, fence=%d), want (%q, %d)",
			heldErr.HolderDeviceID, heldErr.Fence, companionDeviceID, compFence)
	}

	// 2. Host's old fence=1 is rejected on Renew, ValidateFence, and Release.
	if _, err := c.leaseMgr.Renew(c.ctx, atlasBotID, hostDeviceID, hostFence); !errors.Is(err, lease.ErrStaleFence) {
		t.Fatalf("returning host Renew(old fence) err = %v, want ErrStaleFence", err)
	}
	if _, err := c.leaseMgr.ValidateFence(c.ctx, atlasBotID, hostDeviceID, hostFence); !errors.Is(err, lease.ErrStaleFence) {
		t.Fatalf("returning host ValidateFence(old fence) err = %v, want ErrStaleFence", err)
	}
	if err := c.leaseMgr.Release(c.ctx, atlasBotID, hostDeviceID, hostFence); !errors.Is(err, lease.ErrStaleFence) {
		t.Fatalf("returning host Release(old fence) err = %v, want ErrStaleFence", err)
	}

	// 3. TargetResolver continues routing exclusively to companion, and messages
	// still go to the companion while host is back online.
	target, err := c.targetResolver.Resolve(c.ctx, atlasBotID)
	if err != nil {
		t.Fatalf("TargetResolver.Resolve while companion active: %v", err)
	}
	if target.DeviceID != companionDeviceID || target.Fence != compFence {
		t.Fatalf("TargetResolver routed to (%q, fence=%d), want companion (%q, fence=%d)",
			target.DeviceID, target.Fence, companionDeviceID, compFence)
	}

	compReply := c.sendMessageThroughCloud(atlasBotID, failoverConvID, "Host is back; companion should still answer.")
	if compReply.Status != http.StatusOK || compReply.ResponderDevice != companionDeviceID {
		t.Fatalf("expected companion to keep answering until release: status=%d responder=%q target=%q",
			compReply.Status, compReply.ResponderDevice, compReply.Target.DeviceID)
	}

	// Takeover counter must still be exactly 1 (expiry only, zero extra takeovers).
	countsBeforeRelease, _ := c.collectLeaseTakeoverCounts()
	if countsBeforeRelease[lease.TakeoverReasonExpiry] != 1 || countsBeforeRelease[lease.TakeoverReasonRelease] != 0 {
		t.Fatalf("%s before release = %v, want expiry=1 release=0", telemetry.MetricLeaseTakeovers, countsBeforeRelease)
	}
	c.logDrillOutcome(c.ctx, atlasBotID, compReply.RunID, "host_returned_lease_held")

	// 4. Companion explicitly releases fence=2 -> host can now cleanly hand back
	// with strictly monotonic fence=3.
	if err := c.leaseMgr.Release(c.ctx, atlasBotID, companionDeviceID, compFence); err != nil {
		t.Fatalf("companion Release(fence=%d): %v", compFence, err)
	}

	handback, err := c.leaseMgr.Grant(c.ctx, atlasBotID, hostDeviceID)
	if err != nil {
		t.Fatalf("host Grant after companion Release: %v", err)
	}
	wantHostFence := compFence + 1
	if handback.Lease.DeviceID != hostDeviceID || handback.Lease.Fence != wantHostFence {
		t.Fatalf("handback lease = (%q, fence=%d), want (%q, fence=%d)",
			handback.Lease.DeviceID, handback.Lease.Fence, hostDeviceID, wantHostFence)
	}
	if !handback.Takeover || handback.Reason != lease.TakeoverReasonRelease {
		t.Fatalf("handback takeover = (%v, %q), want (true, %q)",
			handback.Takeover, handback.Reason, lease.TakeoverReasonRelease)
	}
	if handback.ActivateCommand == nil || handback.ActivateCommand.DeviceID != hostDeviceID {
		t.Fatalf("expected durable bot.activate command for host on handback, got %+v", handback.ActivateCommand)
	}
	if err := c.host.events.SetFence(c.ctx, atlasBotID, wantHostFence); err != nil {
		t.Fatalf("host SetFence(%d): %v", wantHostFence, err)
	}

	// 5. TargetResolver now routes back to the host, and the host answers over
	// its reconnected tunnel.
	postHandbackTarget, err := c.targetResolver.Resolve(c.ctx, atlasBotID)
	if err != nil {
		t.Fatalf("TargetResolver.Resolve after handback: %v", err)
	}
	if postHandbackTarget.DeviceID != hostDeviceID || postHandbackTarget.Fence != wantHostFence {
		t.Fatalf("post-handback target = (%q, fence=%d), want host (%q, fence=%d)",
			postHandbackTarget.DeviceID, postHandbackTarget.Fence, hostDeviceID, wantHostFence)
	}

	hostReply := c.sendMessageThroughCloud(atlasBotID, failoverConvID, "Welcome back host on fence 3.")
	if hostReply.Status != http.StatusOK || hostReply.Target.DeviceID != hostDeviceID {
		t.Fatalf("post-handback host turn failed: status=%d target=%q", hostReply.Status, hostReply.Target.DeviceID)
	}

	// 6. Companion's superseded fence=2 is now rejected by both LeaseManager and
	// cloud Sync Ingest (split-brain prevented in both directions).
	if _, err := c.leaseMgr.ValidateFence(c.ctx, atlasBotID, companionDeviceID, compFence); !errors.Is(err, lease.ErrStaleFence) {
		t.Fatalf("companion ValidateFence(superseded %d) err = %v, want ErrStaleFence", compFence, err)
	}

	now := c.clock.Now()
	staleCompData, err := json.Marshal(gen.MessageCreatedEvent{
		ID:             "01J0CMP2000000000000MSG001",
		Role:           "assistant",
		Blocks:         []gen.EventMessageBlock{{Kind: "text", Text: "STALE COMPANION AFTER HANDBACK"}},
		ConversationID: failoverConvID,
		CreatedAt:      now.Format(time.RFC3339Nano),
	})
	if err != nil {
		t.Fatalf("marshal stale companion event: %v", err)
	}
	staleCompRes, err := c.ingestor.IngestBatch(c.ctx, syncingest.BatchRequest{
		DeviceID: companionDeviceID,
		Events: []gen.EventEnvelope{
			{
				AccountID:      acmeAccountID,
				DeviceID:       companionDeviceID,
				Seq:            9001,
				BotID:          atlasBotID,
				ConversationID: failoverConvID,
				Fence:          compFence,
				Type:           string(gen.EventTypeMessageCreated),
				At:             now,
				Data:           staleCompData,
			},
		},
	})
	if err != nil {
		t.Fatalf("IngestBatch(stale companion fence): %v", err)
	}
	if staleCompRes.Accepted != 0 || len(staleCompRes.Rejected) != 1 || staleCompRes.Rejected[0].Reason != syncingest.ReasonStaleFence {
		t.Fatalf("stale companion batch = %+v, want 1 stale_fence rejection", staleCompRes)
	}

	countsAfterHandback, _ := c.collectLeaseTakeoverCounts()
	if countsAfterHandback[lease.TakeoverReasonExpiry] != 1 || countsAfterHandback[lease.TakeoverReasonRelease] != 1 {
		t.Fatalf("%s after handback = %v, want expiry=1 release=1", telemetry.MetricLeaseTakeovers, countsAfterHandback)
	}

	c.logDrillOutcome(c.ctx, atlasBotID, hostReply.RunID, "handback_completed")
	c.assertFailoverLogSchema([]string{"host_returned_lease_held", "handback_completed"}, nil)
}

// TestFailoverHandback_HostOnlyPlacementRefusesFailover ensures a bot placed
// exclusively on `host` (`scout`) never fails over to a companion when the host
// dies and its lease expires.
func TestFailoverHandback_HostOnlyPlacementRefusesFailover(t *testing.T) {
	c := newFailoverCluster(t)

	if _, err := c.leaseMgr.Grant(c.ctx, scoutBotID, hostDeviceID); err != nil {
		t.Fatalf("Grant(scout, host): %v", err)
	}

	c.killHost()
	c.clock.Advance(lease.DefaultLeaseTTL + time.Second)

	_, err := placement.CoordinateFailover(
		c.ctx,
		c.placementSvc,
		c.leaseMgr,
		c.interruptedHdl,
		nil,
		scoutBotID,
	)
	if !errors.Is(err, placement.ErrFailoverNotAllowed) {
		t.Fatalf("CoordinateFailover(host-only scout) err = %v, want ErrFailoverNotAllowed", err)
	}

	counts, _ := c.collectLeaseTakeoverCounts()
	if total := counts[lease.TakeoverReasonExpiry] + counts[lease.TakeoverReasonRelease] + counts[lease.TakeoverReasonPin]; total != 0 {
		t.Fatalf("host-only bot recorded %d takeovers, want 0 (%v)", total, counts)
	}
}

// TestFailoverHandback_ExplicitPinHandbackToHost verifies that an explicit
// operator/user `Pin` transfers control back to the reconnected host at
// strictly monotonic `fence+1` (`reason="pin"`) even while the companion lease
// is unexpired.
func TestFailoverHandback_ExplicitPinHandbackToHost(t *testing.T) {
	c := newFailoverCluster(t)

	_, _ = startHostConversationAndInFlightRun(t, c)
	outcome, _ := runFailoverToCompanion(t, c)
	compFence := outcome.LeaseTransition.Lease.Fence

	c.connectHost()

	// Unsolicited Grant still fails; explicit Pin succeeds with monotonic fence+1.
	if _, err := c.leaseMgr.Grant(c.ctx, atlasBotID, hostDeviceID); !errors.Is(err, lease.ErrLeaseHeld) {
		t.Fatalf("unsolicited Grant err = %v, want ErrLeaseHeld", err)
	}

	pinRes, err := c.leaseMgr.Pin(c.ctx, atlasBotID, hostDeviceID)
	if err != nil {
		t.Fatalf("Pin(host): %v", err)
	}
	wantFence := compFence + 1
	if pinRes.Lease.DeviceID != hostDeviceID || pinRes.Lease.Fence != wantFence {
		t.Fatalf("pin lease = (%q, fence=%d), want (%q, fence=%d)",
			pinRes.Lease.DeviceID, pinRes.Lease.Fence, hostDeviceID, wantFence)
	}
	if !pinRes.Takeover || pinRes.Reason != lease.TakeoverReasonPin {
		t.Fatalf("pin takeover = (%v, %q), want (true, %q)",
			pinRes.Takeover, pinRes.Reason, lease.TakeoverReasonPin)
	}

	target, err := c.targetResolver.Resolve(c.ctx, atlasBotID)
	if err != nil {
		t.Fatalf("TargetResolver.Resolve after Pin: %v", err)
	}
	if target.DeviceID != hostDeviceID || target.Fence != wantFence {
		t.Fatalf("post-pin target = (%q, fence=%d), want (%q, fence=%d)",
			target.DeviceID, target.Fence, hostDeviceID, wantFence)
	}

	if _, err := c.leaseMgr.ValidateFence(c.ctx, atlasBotID, companionDeviceID, compFence); !errors.Is(err, lease.ErrStaleFence) {
		t.Fatalf("companion ValidateFence after Pin err = %v, want ErrStaleFence", err)
	}

	counts, _ := c.collectLeaseTakeoverCounts()
	if counts[lease.TakeoverReasonExpiry] != 1 || counts[lease.TakeoverReasonPin] != 1 {
		t.Fatalf("%s after Pin = %v, want expiry=1 pin=1", telemetry.MetricLeaseTakeovers, counts)
	}
}

package research

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/devices"
	storeprodcap "github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	portprodcap "github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

// TestRememberBundleDeviceEvictionNoPanicAndBoundedCapacity verifies Bugbot
// Round 2 & Round 3 Finding 2: rememberBundleDevice uses a deterministic FIFO
// ring bounded to maxTrackedBundleDevs, evicts the exact oldest pin without
// ever panicking on single-entry accounts, and keeps ring + map counts aligned.
func TestRememberBundleDeviceEvictionNoPanicAndBoundedCapacity(t *testing.T) {
	h := &Handler{
		bundleDevices: make(map[string]map[string]string),
	}

	// Fill to exact capacity with 1 entry per distinct account.
	for i := 0; i < maxTrackedBundleDevs; i++ {
		acct := fmt.Sprintf("acct-%05d", i)
		bid := fmt.Sprintf("bundle-%05d", i)
		did := fmt.Sprintf("dev-%05d", i)
		h.rememberBundleDevice(acct, bid, did)
	}
	if len(h.bundleDeviceRing) != maxTrackedBundleDevs {
		t.Fatalf("filled ring len = %d, want %d", len(h.bundleDeviceRing), maxTrackedBundleDevs)
	}

	// 1. Strict FIFO eviction check: inserting one new pin evicts acct-00000/bundle-00000
	//    while retaining acct-00001..acct-04095.
	h.rememberBundleDevice("acct-fifo-new", "bundle-fifo-new", "dev-fifo-new")
	if _, ok := h.lookupBundleDevice("acct-00000", "bundle-00000"); ok {
		t.Fatalf("expected oldest pin acct-00000/bundle-00000 to be evicted first")
	}
	if got, ok := h.lookupBundleDevice("acct-00001", "bundle-00001"); !ok || got != "dev-00001" {
		t.Fatalf("expected second-oldest pin acct-00001 retained, got (%q, %v)", got, ok)
	}
	if got, ok := h.lookupBundleDevice("acct-fifo-new", "bundle-fifo-new"); !ok || got != "dev-fifo-new" {
		t.Fatalf("expected newly inserted pin retained, got (%q, %v)", got, ok)
	}

	// 2. Repeatedly insert into the EXACT account about to be evicted at ring head
	//    (single-entry account self-eviction!) and into brand-new accounts across 500
	//    iterations to guarantee zero nil-map panics and bounded ring length.
	for i := 1; i <= 250; i++ {
		nextEvictAcct := fmt.Sprintf("acct-%05d", i)
		newBid := fmt.Sprintf("bundle-reinsert-%05d", i)
		did := fmt.Sprintf("dev-reinsert-%05d", i)
		h.rememberBundleDevice(nextEvictAcct, newBid, did)
		if got, ok := h.lookupBundleDevice(nextEvictAcct, newBid); !ok || got != did {
			t.Fatalf("iter %d self-evict account lookup = (%q, %v), want (%q, true)", i, got, ok, did)
		}
		if len(h.bundleDeviceRing) != maxTrackedBundleDevs {
			t.Fatalf("iter %d ring len = %d, want %d", i, len(h.bundleDeviceRing), maxTrackedBundleDevs)
		}

		brandNewAcct := fmt.Sprintf("acct-new-%05d", i)
		brandNewBid := fmt.Sprintf("bundle-new-acct-%05d", i)
		brandNewDid := fmt.Sprintf("dev-new-%05d", i)
		h.rememberBundleDevice(brandNewAcct, brandNewBid, brandNewDid)
		if got, ok := h.lookupBundleDevice(brandNewAcct, brandNewBid); !ok || got != brandNewDid {
			t.Fatalf("iter %d brand-new account lookup = (%q, %v), want (%q, true)", i, got, ok, brandNewDid)
		}
		if len(h.bundleDeviceRing) != maxTrackedBundleDevs {
			t.Fatalf("iter %d ring len = %d, want %d", i, len(h.bundleDeviceRing), maxTrackedBundleDevs)
		}
	}

	// 3. Updating an already-tracked (acct, bundle) overwrites in place without shifting ring.
	headBefore := h.bundleDeviceHead
	h.rememberBundleDevice("acct-new-00001", "bundle-new-acct-00001", "dev-updated")
	if got, ok := h.lookupBundleDevice("acct-new-00001", "bundle-new-acct-00001"); !ok || got != "dev-updated" {
		t.Fatalf("in-place update lookup = (%q, %v), want (%q, true)", got, ok, "dev-updated")
	}
	if h.bundleDeviceHead != headBefore {
		t.Fatalf("in-place update shifted ring head from %d to %d", headBefore, h.bundleDeviceHead)
	}

	// 4. Verify map entry count exactly equals len(bundleDeviceRing) and zero empty maps leak.
	actual := 0
	for acct, m := range h.bundleDevices {
		if len(m) == 0 {
			t.Fatalf("empty inner map leaked for account %q", acct)
		}
		actual += len(m)
	}
	if actual != len(h.bundleDeviceRing) {
		t.Fatalf("actual map entry count %d != ring len %d", actual, len(h.bundleDeviceRing))
	}
}

type noopAuditRecorder struct{}

func (noopAuditRecorder) Record(_ context.Context, _ audit.Entry) (approvals.AuditEvent, error) {
	return approvals.AuditEvent{}, nil
}

type recordingForwarder struct {
	failErr  error
	requests []string
	onCall   func(deviceID string)
}

func (f *recordingForwarder) Forward(w http.ResponseWriter, r *http.Request, deviceID string) error {
	f.requests = append(f.requests, r.Method+" "+r.URL.Path+"@"+deviceID)
	if f.onCall != nil {
		f.onCall(deviceID)
	}
	if f.failErr != nil {
		return f.failErr
	}
	w.WriteHeader(http.StatusOK)
	return nil
}

type recordingCommands struct {
	enqueued []ports.Command
}

func (c *recordingCommands) Enqueue(_ context.Context, deviceID, cmdType string, payload json.RawMessage) (ports.Command, error) {
	cmd := ports.Command{DeviceID: deviceID, Type: cmdType, Payload: payload}
	c.enqueued = append(c.enqueued, cmd)
	return cmd, nil
}

type staticDeviceResolver string

func (s staticDeviceResolver) ResolveDevice(_ context.Context, _, _ string) (string, error) {
	return string(s), nil
}

type mapDeviceRepo map[string]devices.Device

func (m mapDeviceRepo) Get(_ context.Context, id string) (devices.Device, error) {
	if d, ok := m[id]; ok {
		return d, nil
	}
	return devices.Device{}, ports.ErrNotFound
}

// TestTerminalReadsAndCancelRetainPinsAndSkipTerminalCancelDispatch verifies
// Bugbot Round 3 Finding 2:
//  1. Terminal reads (Get/List/Export) and CancelResearchBundle NEVER drop pins.
//  2. CancelResearchBundle skips dispatchCancelToCompanion completely when
//     row.Status is already terminal (done / failed / canceled / cancelled).
//  3. CreateResearchBundle records rememberBundleDevice BEFORE dispatchStartToCompanion
//     (visible even while Forward is in flight or if dispatch returns gen.Local).
//  4. Local-only bundles (deviceID == "") pin localDevicePinSentinel so cancel
//     never falls back to DeviceResolver.
func TestTerminalReadsAndCancelRetainPinsAndSkipTerminalCancelDispatch(t *testing.T) {
	const (
		acctID      = "01J0ACME000000000000000001"
		botID       = "01J0ATLS000000000000000001"
		activeDevID = "01J0DEV0000000000000000001"
		pinnedDevID = "01J0DEV0000000000000000002"
		bDone       = "01J0BNDL000000000000000001"
		bFailed     = "01J0BNDL000000000000000002"
		bCanceled   = "01J0BNDL000000000000000003"
		bActiveRev  = "01J0BNDL000000000000000004"
	)
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	revokedAt := now.Add(-time.Minute)
	clk := fakes.NewFakeClock(now)
	bundles := fakes.NewMemoryRepo[storeprodcap.ResearchBundle](
		func(b storeprodcap.ResearchBundle) string { return b.ID },
	)

	devRepo := mapDeviceRepo{
		activeDevID: {ID: activeDevID, AccountID: acctID, Kind: devices.DeviceKindCompanion, CreatedAt: now},
		pinnedDevID: {ID: pinnedDevID, AccountID: acctID, Kind: devices.DeviceKindDesktop, CreatedAt: now, RevokedAt: &revokedAt},
	}
	fwd := &recordingForwarder{}
	cmds := &recordingCommands{}

	acctCtx := ports.WithAccount(context.Background(), acctID)
	for _, row := range []storeprodcap.ResearchBundle{
		{ID: bDone, AccountID: acctID, BotID: botID, Title: "Done", Query: "q1", Status: string(portprodcap.ResearchStatusDone), SubQuestions: "[]", Contradictions: "[]", ArtifactFormat: "markdown", StorageTier: "cloud", CreatedAt: now, UpdatedAt: now},
		{ID: bFailed, AccountID: acctID, BotID: botID, Title: "Failed", Query: "q2", Status: string(portprodcap.ResearchStatusFailed), SubQuestions: "[]", Contradictions: "[]", ArtifactFormat: "markdown", StorageTier: "cloud", CreatedAt: now, UpdatedAt: now},
		{ID: bCanceled, AccountID: acctID, BotID: botID, Title: "Canceled", Query: "q3", Status: "canceled", SubQuestions: "[]", Contradictions: "[]", ArtifactFormat: "markdown", StorageTier: "cloud", CreatedAt: now, UpdatedAt: now},
		{ID: bActiveRev, AccountID: acctID, BotID: botID, Title: "Active On Revoked Pin", Query: "q4", Status: string(portprodcap.ResearchStatusGathering), SubQuestions: "[]", Contradictions: "[]", ArtifactFormat: "markdown", StorageTier: "cloud", CreatedAt: now, UpdatedAt: now},
	} {
		if err := bundles.Put(acctCtx, row); err != nil {
			t.Fatalf("seed bundle %s: %v", row.ID, err)
		}
	}

	h, err := NewHandler(Config{
		Bundles:        bundles,
		Devices:        devRepo,
		Forwarder:      fwd,
		Commands:       cmds,
		DeviceResolver: staticDeviceResolver(activeDevID),
		Audit:          noopAuditRecorder{},
		Clock:          clk,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	h.rememberBundleDevice(acctID, bDone, pinnedDevID)
	h.rememberBundleDevice(acctID, bActiveRev, pinnedDevID)

	reqCtx := enforcer.WithPrincipal(context.Background(), enforcer.Principal{
		Subject:   "user:01J0USER000000000000000001",
		AccountID: acctID,
	})

	// 1. Terminal reads (Get, List, Export) must retain pins (never forget them).
	if _, err := h.GetResearchBundle(reqCtx, gen.GetResearchBundleRequestObject{Id: bDone}); err != nil {
		t.Fatalf("GetResearchBundle: %v", err)
	}
	if _, err := h.ListResearchBundles(reqCtx, gen.ListResearchBundlesRequestObject{}); err != nil {
		t.Fatalf("ListResearchBundles: %v", err)
	}
	if _, err := h.ExportResearchArtifact(reqCtx, gen.ExportResearchArtifactRequestObject{Id: bDone}); err != nil {
		t.Fatalf("ExportResearchArtifact: %v", err)
	}
	if got, ok := h.lookupBundleDevice(acctID, bDone); !ok || got != pinnedDevID {
		t.Fatalf("terminal reads must retain pin for bDone, got (%q, %v)", got, ok)
	}

	// 2. CancelResearchBundle on already-terminal bundles (even unpinned bFailed & bCanceled!)
	//    must skip dispatchCancelToCompanion completely (zero forwards, zero queued commands).
	for _, termID := range []string{bDone, bFailed, bCanceled} {
		if _, err := h.CancelResearchBundle(reqCtx, gen.CancelResearchBundleRequestObject{Id: termID}); err != nil {
			t.Fatalf("CancelResearchBundle(%s): %v", termID, err)
		}
	}
	if len(fwd.requests) != 0 || len(cmds.enqueued) != 0 {
		t.Fatalf("already-terminal cancel must not dispatch to companion; got fwd=%v cmds=%+v", fwd.requests, cmds.enqueued)
	}

	// 3. CancelResearchBundle on active bActiveRev (pinned to revoked pinnedDevID) skips
	//    fallback AND retains the pin so repeated cancels never fall back to activeDevID.
	if _, err := h.CancelResearchBundle(reqCtx, gen.CancelResearchBundleRequestObject{Id: bActiveRev}); err != nil {
		t.Fatalf("CancelResearchBundle(%s): %v", bActiveRev, err)
	}
	if got, ok := h.lookupBundleDevice(acctID, bActiveRev); !ok || got != pinnedDevID {
		t.Fatalf("cancel must retain pin for bActiveRev, got (%q, %v)", got, ok)
	}
	if len(fwd.requests) != 0 || len(cmds.enqueued) != 0 {
		t.Fatalf("revoked pinned cancel must not dispatch to fallback device; got fwd=%v cmds=%+v", fwd.requests, cmds.enqueued)
	}

	// 4. CreateResearchBundle records rememberBundleDevice BEFORE dispatchStartToCompanion
	//    so an in-flight Forward sees wasPinned == true, AND even if Forward fails with
	//    Commands == nil (dispatch_mode=local), the explicit device pin is already recorded!
	devRepo[pinnedDevID] = devices.Device{ID: pinnedDevID, AccountID: acctID, Kind: devices.DeviceKindDesktop, CreatedAt: now}
	var seenPinnedDuringForward bool
	var createdIDDuringForward string
	failingFwd := &recordingForwarder{
		failErr: errors.New("transient tunnel error"),
		onCall: func(devID string) {
			h.bundleDeviceMu.RLock()
			defer h.bundleDeviceMu.RUnlock()
			for bid, pinned := range h.bundleDevices[acctID] {
				if pinned == devID && bid != bDone && bid != bActiveRev {
					seenPinnedDuringForward = true
					createdIDDuringForward = bid
				}
			}
		},
	}
	hPrePin, err := NewHandler(Config{
		Bundles:        bundles,
		Devices:        devRepo,
		Forwarder:      failingFwd,
		Commands:       nil, // dispatchStartToCompanion returns gen.Local on Forward error
		DeviceResolver: staticDeviceResolver(activeDevID),
		Audit:          noopAuditRecorder{},
		Clock:          clk,
	})
	if err != nil {
		t.Fatalf("NewHandler(hPrePin): %v", err)
	}
	failingFwd.onCall = func(devID string) {
		hPrePin.bundleDeviceMu.RLock()
		defer hPrePin.bundleDeviceMu.RUnlock()
		for bid, pinned := range hPrePin.bundleDevices[acctID] {
			if pinned == devID {
				seenPinnedDuringForward = true
				createdIDDuringForward = bid
			}
		}
	}
	explicitDev := pinnedDevID
	createResp, err := hPrePin.CreateResearchBundle(reqCtx, gen.CreateResearchBundleRequestObject{
		Body: &gen.CreateResearchBundleRequest{
			BotId:    botID,
			DeviceId: &explicitDev,
			Title:    "Pre-Dispatch Pin Test",
			Query:    "Pin must exist before Forward begins.",
		},
	})
	if err != nil {
		t.Fatalf("CreateResearchBundle: %v", err)
	}
	created201, ok := createResp.(gen.CreateResearchBundle201JSONResponse)
	if !ok {
		t.Fatalf("expected 201 response, got %T", createResp)
	}
	if !seenPinnedDuringForward || createdIDDuringForward != created201.Body.Id {
		t.Fatalf("expected pin recorded BEFORE Forward ran (seen=%v id=%q want=%q)", seenPinnedDuringForward, createdIDDuringForward, created201.Body.Id)
	}
	if created201.Body.DispatchMode == nil || *created201.Body.DispatchMode != gen.ResearchBundleDetailDispatchModeLocal {
		t.Fatalf("expected fallback dispatch_mode=local when Forward fails & Commands==nil, got %v", created201.Body.DispatchMode)
	}
	if got, ok := hPrePin.lookupBundleDevice(acctID, created201.Body.Id); !ok || got != pinnedDevID {
		t.Fatalf("expected explicit device pin preserved after local fallback, got (%q, %v)", got, ok)
	}

	// 5. Local-only bundle (deviceID == "") pins localDevicePinSentinel so cancel never falls back to DeviceResolver.
	hLocal, err := NewHandler(Config{
		Bundles:        bundles,
		Devices:        devRepo,
		Forwarder:      fwd,
		Commands:       cmds,
		DeviceResolver: staticDeviceResolver(""), // initially unresolved at create
		Audit:          noopAuditRecorder{},
		Clock:          clk,
	})
	if err != nil {
		t.Fatalf("NewHandler(hLocal): %v", err)
	}
	localResp, err := hLocal.CreateResearchBundle(reqCtx, gen.CreateResearchBundleRequestObject{
		Body: &gen.CreateResearchBundleRequest{
			BotId: botID,
			Title: "Local Sentinel Test",
			Query: "Unresolved create must pin local sentinel.",
		},
	})
	if err != nil {
		t.Fatalf("CreateResearchBundle(local): %v", err)
	}
	local201 := localResp.(gen.CreateResearchBundle201JSONResponse)
	// Later, a device becomes resolvable for this bot; cancelling the local-only bundle must still NOT dispatch to it!
	hLocal.deviceResolver = staticDeviceResolver(activeDevID)
	if _, err := hLocal.CancelResearchBundle(reqCtx, gen.CancelResearchBundleRequestObject{Id: local201.Body.Id}); err != nil {
		t.Fatalf("CancelResearchBundle(local): %v", err)
	}
	if len(fwd.requests) != 0 || len(cmds.enqueued) != 0 {
		t.Fatalf("local-only bundle cancel must not dispatch to newly resolved device; got fwd=%v cmds=%+v", fwd.requests, cmds.enqueued)
	}
}

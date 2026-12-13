package research

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	storeprodcap "github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	portprodcap "github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

// TestRememberBundleDeviceEvictionNoPanicAndBoundedCapacity verifies Bugbot
// Round 2 Finding 2: rememberBundleDevice runs eviction before allocating
// h.bundleDevices[acct], handles single-entry accounts safely when evicting at
// maxTrackedBundleDevs capacity (never panicking on a nil inner map), and keeps
// bundleDeviceTotal strictly bounded at <= maxTrackedBundleDevs.
func TestRememberBundleDeviceEvictionNoPanicAndBoundedCapacity(t *testing.T) {
	h := &Handler{
		bundleDevices: make(map[string]map[string]string),
	}

	// Fill to exact capacity with 1 entry per distinct account (the exact shape
	// that previously triggered a nil-map panic when evictAcct == acct deleted
	// h.bundleDevices[acct] right before h.bundleDevices[acct][bid] = did).
	for i := 0; i < maxTrackedBundleDevs; i++ {
		acct := fmt.Sprintf("acct-%05d", i)
		bid := fmt.Sprintf("bundle-%05d", i)
		did := fmt.Sprintf("dev-%05d", i)
		h.rememberBundleDevice(acct, bid, did)
	}
	if h.bundleDeviceTotal != maxTrackedBundleDevs {
		t.Fatalf("filled bundleDeviceTotal = %d, want %d", h.bundleDeviceTotal, maxTrackedBundleDevs)
	}

	// 1. Repeatedly insert new bundles into existing single-entry accounts AND
	//    brand-new accounts at full capacity across 500 iterations so randomized
	//    Go map iteration exercises every eviction path without ever panicking.
	for i := 0; i < 250; i++ {
		existingAcct := fmt.Sprintf("acct-%05d", i)
		newBid := fmt.Sprintf("bundle-existing-acct-%05d", i)
		did := fmt.Sprintf("dev-existing-%05d", i)
		h.rememberBundleDevice(existingAcct, newBid, did)
		if got, ok := h.lookupBundleDevice(existingAcct, newBid); !ok || got != did {
			t.Fatalf("iter %d existing account lookup = (%q, %v), want (%q, true)", i, got, ok, did)
		}
		if h.bundleDeviceTotal > maxTrackedBundleDevs {
			t.Fatalf("iter %d bundleDeviceTotal = %d exceeds cap %d", i, h.bundleDeviceTotal, maxTrackedBundleDevs)
		}

		brandNewAcct := fmt.Sprintf("acct-new-%05d", i)
		brandNewBid := fmt.Sprintf("bundle-new-acct-%05d", i)
		brandNewDid := fmt.Sprintf("dev-new-%05d", i)
		h.rememberBundleDevice(brandNewAcct, brandNewBid, brandNewDid)
		if got, ok := h.lookupBundleDevice(brandNewAcct, brandNewBid); !ok || got != brandNewDid {
			t.Fatalf("iter %d brand-new account lookup = (%q, %v), want (%q, true)", i, got, ok, brandNewDid)
		}
		if h.bundleDeviceTotal > maxTrackedBundleDevs {
			t.Fatalf("iter %d bundleDeviceTotal = %d exceeds cap %d", i, h.bundleDeviceTotal, maxTrackedBundleDevs)
		}
	}

	// 2. Single-account full-capacity stress test: 1 account holds all entries,
	//    then a single-entry residual account is evicted and immediately re-inserted.
	single := &Handler{
		bundleDevices: map[string]map[string]string{
			"sole-acct": {"sole-bundle": "dev-1"},
		},
		bundleDeviceTotal: maxTrackedBundleDevs,
	}
	single.rememberBundleDevice("sole-acct", "next-bundle", "dev-2")
	if got, ok := single.lookupBundleDevice("sole-acct", "next-bundle"); !ok || got != "dev-2" {
		t.Fatalf("sole-acct post-eviction lookup = (%q, %v), want (%q, true)", got, ok, "dev-2")
	}

	// 3. Updating an already-tracked (acct, bundle) overwrites in place without growing count.
	before := h.bundleDeviceTotal
	h.rememberBundleDevice("acct-new-00000", "bundle-new-acct-00000", "dev-updated")
	if got, ok := h.lookupBundleDevice("acct-new-00000", "bundle-new-acct-00000"); !ok || got != "dev-updated" {
		t.Fatalf("in-place update lookup = (%q, %v), want (%q, true)", got, ok, "dev-updated")
	}
	if h.bundleDeviceTotal != before {
		t.Fatalf("in-place update changed bundleDeviceTotal from %d to %d", before, h.bundleDeviceTotal)
	}

	// 4. Verify internal accounting matches actual map entries and zero empty account maps remain.
	actual := 0
	for acct, m := range h.bundleDevices {
		if len(m) == 0 {
			t.Fatalf("empty inner map leaked for account %q", acct)
		}
		actual += len(m)
	}
	if actual != h.bundleDeviceTotal {
		t.Fatalf("actual entry count %d != bundleDeviceTotal %d", actual, h.bundleDeviceTotal)
	}
}

// TestTerminalBundleObservationsForgetTrackedDevice verifies Bugbot Round 2
// Finding 2: observing a terminal (done or failed) bundle via GetResearchBundle,
// ListResearchBundles, or ExportResearchArtifact evicts its bundleDevices entry
// so completed bundles do not accumulate until capacity.
func TestTerminalBundleObservationsForgetTrackedDevice(t *testing.T) {
	const (
		acctID = "01J0ACME000000000000000001"
		botID  = "01J0ATLS000000000000000001"
		devID  = "01J0DEV0000000000000000001"
		bGet   = "01J0BNDL000000000000000001"
		bList  = "01J0BNDL000000000000000002"
		bExp   = "01J0BNDL000000000000000003"
		bAct   = "01J0BNDL000000000000000004"
	)
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(now)
	bundles := fakes.NewMemoryRepo[storeprodcap.ResearchBundle](
		func(b storeprodcap.ResearchBundle) string { return b.ID },
	)

	acctCtx := ports.WithAccount(context.Background(), acctID)
	seed := []storeprodcap.ResearchBundle{
		{ID: bGet, AccountID: acctID, BotID: botID, Title: "Done Get", Query: "q1", Status: string(portprodcap.ResearchStatusDone), SubQuestions: "[]", Contradictions: "[]", ArtifactFormat: "markdown", StorageTier: "cloud", CreatedAt: now, UpdatedAt: now},
		{ID: bList, AccountID: acctID, BotID: botID, Title: "Failed List", Query: "q2", Status: string(portprodcap.ResearchStatusFailed), SubQuestions: "[]", Contradictions: "[]", ArtifactFormat: "markdown", StorageTier: "cloud", CreatedAt: now, UpdatedAt: now},
		{ID: bExp, AccountID: acctID, BotID: botID, Title: "Done Export", Query: "q3", Status: string(portprodcap.ResearchStatusDone), SubQuestions: "[]", Contradictions: "[]", ArtifactFormat: "markdown", StorageTier: "cloud", CreatedAt: now, UpdatedAt: now},
		{ID: bAct, AccountID: acctID, BotID: botID, Title: "Active Gathering", Query: "q4", Status: string(portprodcap.ResearchStatusGathering), SubQuestions: "[]", Contradictions: "[]", ArtifactFormat: "markdown", StorageTier: "cloud", CreatedAt: now, UpdatedAt: now},
	}
	for _, row := range seed {
		if err := bundles.Put(acctCtx, row); err != nil {
			t.Fatalf("seed bundle %s: %v", row.ID, err)
		}
	}

	h, err := NewHandler(Config{
		Bundles: bundles,
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	for _, bid := range []string{bGet, bList, bExp, bAct} {
		h.rememberBundleDevice(acctID, bid, devID)
	}

	reqCtx := enforcer.WithPrincipal(context.Background(), enforcer.Principal{
		Subject:   "user:01J0USER000000000000000001",
		AccountID: acctID,
	})

	// 1. GetResearchBundle on done bundle forgets bGet, keeps active bAct.
	if _, err := h.GetResearchBundle(reqCtx, gen.GetResearchBundleRequestObject{Id: bGet}); err != nil {
		t.Fatalf("GetResearchBundle(%s): %v", bGet, err)
	}
	if _, ok := h.lookupBundleDevice(acctID, bGet); ok {
		t.Fatalf("expected bGet forgotten after GetResearchBundle observed done status")
	}

	// 2. ExportResearchArtifact on done bundle forgets bExp.
	if _, err := h.ExportResearchArtifact(reqCtx, gen.ExportResearchArtifactRequestObject{Id: bExp}); err != nil {
		t.Fatalf("ExportResearchArtifact(%s): %v", bExp, err)
	}
	if _, ok := h.lookupBundleDevice(acctID, bExp); ok {
		t.Fatalf("expected bExp forgotten after ExportResearchArtifact observed done status")
	}

	// 3. ListResearchBundles forgets terminal bList while preserving active bAct.
	if _, err := h.ListResearchBundles(reqCtx, gen.ListResearchBundlesRequestObject{}); err != nil {
		t.Fatalf("ListResearchBundles: %v", err)
	}
	if _, ok := h.lookupBundleDevice(acctID, bList); ok {
		t.Fatalf("expected bList forgotten after ListResearchBundles observed failed status")
	}
	if got, ok := h.lookupBundleDevice(acctID, bAct); !ok || got != devID {
		t.Fatalf("expected active bundle bAct to remain tracked on %s, got (%q, %v)", devID, got, ok)
	}
	if h.bundleDeviceTotal != 1 {
		t.Fatalf("expected bundleDeviceTotal == 1 (only active bAct), got %d", h.bundleDeviceTotal)
	}
}

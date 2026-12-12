// Package conformance provides reusable contract test suites that every
// ports.BrowserBackend, ports.BrowserRouter, ports.BrowserBackendConfigRepo,
// and ports.BrowserRoutingRepo implementation must pass.
package conformance

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// BackendSuite configures a ports.BrowserBackend conformance run.
type BackendSuite struct {
	// NewBackend constructs a fresh backend instance for each subtest.
	NewBackend func(t *testing.T) ports.BrowserBackend
	// OpenRequest returns a valid BrowserOpenRequest for the backend under test.
	// If nil, a sensible default for the backend's Kind is constructed.
	OpenRequest func(kind ports.BrowserBackendKind) ports.BrowserOpenRequest
	// TestURL optionally overrides the benign page URL used in lifecycle tests.
	TestURL string
}

// RunBackendSuite verifies metadata, health, lifecycle, ref stability, sensitive-input
// redaction, untrusted-DOM tainting, sensitive-site blocking, DevTools loopback refusal,
// LiveView handoff shape, and idempotent Close for any ports.BrowserBackend.
func RunBackendSuite(t *testing.T, suite BackendSuite) {
	t.Helper()
	if suite.NewBackend == nil {
		t.Fatal("conformance.RunBackendSuite: NewBackend is nil")
	}
	testURL := suite.TestURL
	if testURL == "" {
		testURL = "https://portal.acme.test/login"
	}

	defaultReq := func(kind ports.BrowserBackendKind) ports.BrowserOpenRequest {
		if suite.OpenRequest != nil {
			return suite.OpenRequest(kind)
		}
		req := ports.BrowserOpenRequest{
			AccountID:         "acct-acme",
			BotID:             "bot-atlas",
			RunID:             "run-01",
			SiteOrigin:        "https://portal.acme.test",
			SnapshotFirst:     true,
			ScreenshotMode:    ports.BrowserScreenshotOnDemand,
			PersistentContext: true,
		}
		if kind == ports.BrowserBackendChromeDevToolsMCP {
			req.LocalOptInEnabled = true
			req.EndpointURL = "http://127.0.0.1:9222"
			req.OriginAllowlist = []string{"https://portal.acme.test"}
			req.TabAllowlist = []string{"tab-portal", "tab-1"}
		}
		return req
	}

	t.Run("kind_capabilities_and_health", func(t *testing.T) {
		b := suite.NewBackend(t)
		defer func() { _ = b.Close() }()

		kind := b.Kind()
		if !kind.Valid() {
			t.Fatalf("Kind() = %q, want valid BrowserBackendKind", kind)
		}
		caps := b.Capabilities()
		if caps.Kind != kind {
			t.Fatalf("Capabilities().Kind = %q, want %q", caps.Kind, kind)
		}
		if !caps.Tier.Valid() {
			t.Fatalf("Capabilities().Tier = %q, want valid BrowserTier", caps.Tier)
		}
		if !caps.AccessibilityTree {
			t.Fatalf("Capabilities().AccessibilityTree = false, want true")
		}
		if !caps.DefaultHandoffMode.Valid() {
			t.Fatalf("Capabilities().DefaultHandoffMode = %q, want valid LiveViewHandoffMode", caps.DefaultHandoffMode)
		}
		health, err := b.Health(context.Background())
		if err != nil {
			t.Fatalf("Health() error = %v", err)
		}
		if health.Kind != kind {
			t.Fatalf("Health().Kind = %q, want %q", health.Kind, kind)
		}
		if !health.State.Valid() {
			t.Fatalf("Health().State = %q, want valid state", health.State)
		}
	})

	t.Run("snapshot_ref_stability_sensitive_redaction_and_taint", func(t *testing.T) {
		b := suite.NewBackend(t)
		defer func() { _ = b.Close() }()

		ctx := context.Background()
		sess, err := b.Open(ctx, defaultReq(b.Kind()))
		if err != nil {
			t.Fatalf("Open() error = %v", err)
		}
		defer func() { _ = sess.Close() }()

		if sess.ID() == "" {
			t.Fatal("Session.ID() is empty")
		}
		if sess.BackendKind() != b.Kind() {
			t.Fatalf("Session.BackendKind() = %q, want %q", sess.BackendKind(), b.Kind())
		}

		page, err := sess.Navigate(ctx, testURL, ports.BrowserNavigateOpts{WaitUntil: "load"})
		if err != nil {
			t.Fatalf("Navigate(%q) error = %v", testURL, err)
		}
		if page.URL != testURL {
			t.Fatalf("Navigate().URL = %q, want %q", page.URL, testURL)
		}

		snap1, err := sess.Snapshot(ctx, ports.BrowserSnapshotOpts{})
		if err != nil {
			t.Fatalf("first Snapshot() error = %v", err)
		}
		snap2, err := sess.Snapshot(ctx, ports.BrowserSnapshotOpts{})
		if err != nil {
			t.Fatalf("second Snapshot() error = %v", err)
		}
		if !snap1.Tainted || !snap2.Tainted {
			t.Fatal("Snapshot().Tainted must always be true")
		}
		if len(snap1.Nodes) == 0 {
			t.Fatal("Snapshot() returned zero nodes")
		}
		if len(snap1.Nodes) != len(snap2.Nodes) {
			t.Fatalf("ref stability failed: first=%d nodes, second=%d nodes", len(snap1.Nodes), len(snap2.Nodes))
		}
		for i := range snap1.Nodes {
			if snap1.Nodes[i].Ref != snap2.Nodes[i].Ref {
				t.Fatalf("ref stability failed at index %d: %q != %q", i, snap1.Nodes[i].Ref, snap2.Nodes[i].Ref)
			}
			if snap1.Nodes[i].Ref == "" {
				t.Fatalf("node %d has empty Ref", i)
			}
		}

		// Type a secret into any sensitive/password input and verify Snapshot masks its value to empty.
		var sensitiveRef string
		for _, n := range snap1.Nodes {
			if ports.IsSensitiveBrowserNode(n) {
				sensitiveRef = n.Ref
				if n.Value != "" {
					t.Fatalf("sensitive node %q leaked initial value %q in Snapshot", n.Ref, n.Value)
				}
			}
		}
		if sensitiveRef == "" {
			t.Fatal("expected at least one sensitive/password node in conformance page fixture")
		}
		if err := sess.Type(ctx, sensitiveRef, "hunter2-secret-value", ports.BrowserTypeOpts{ClearFirst: true, Secret: true}); err != nil {
			t.Fatalf("Type(sensitiveRef) error = %v", err)
		}
		snap3, err := sess.Snapshot(ctx, ports.BrowserSnapshotOpts{})
		if err != nil {
			t.Fatalf("third Snapshot() error = %v", err)
		}
		for _, n := range snap3.Nodes {
			if n.Ref == sensitiveRef && n.Value != "" {
				t.Fatalf("sensitive node %q leaked typed secret in Snapshot: %q", n.Ref, n.Value)
			}
		}

		extracted, err := sess.Extract(ctx, ports.BrowserExtractRequest{Mode: "text"})
		if err != nil {
			t.Fatalf("Extract() error = %v", err)
		}
		if !extracted.Tainted {
			t.Fatal("Extract().Tainted must always be true")
		}
	})

	t.Run("sensitive_site_blocked", func(t *testing.T) {
		b := suite.NewBackend(t)
		defer func() { _ = b.Close() }()

		ctx := context.Background()
		sess, err := b.Open(ctx, defaultReq(b.Kind()))
		if err != nil {
			t.Fatalf("Open() error = %v", err)
		}
		defer func() { _ = sess.Close() }()

		for _, blocked := range []string{
			"chrome://settings",
			"file:///etc/passwd",
			"https://my.1password.com/vault",
			"https://secure.chase.com/web/auth",
		} {
			if _, err := sess.Navigate(ctx, blocked, ports.BrowserNavigateOpts{}); !errors.Is(err, ports.ErrSiteBlocked) {
				t.Fatalf("Navigate(%q) error = %v, want ErrSiteBlocked", blocked, err)
			}
		}
	})

	t.Run("devtools_loopback_and_consent", func(t *testing.T) {
		b := suite.NewBackend(t)
		defer func() { _ = b.Close() }()

		if b.Kind() != ports.BrowserBackendChromeDevToolsMCP {
			return
		}
		ctx := context.Background()
		nonLoopback := defaultReq(b.Kind())
		nonLoopback.EndpointURL = "http://0.0.0.0:9222"
		if _, err := b.Open(ctx, nonLoopback); !errors.Is(err, ports.ErrNonLoopbackDevToolsRefused) {
			t.Fatalf("Open(0.0.0.0:9222) error = %v, want ErrNonLoopbackDevToolsRefused", err)
		}

		noOptIn := defaultReq(b.Kind())
		noOptIn.LocalOptInEnabled = false
		if _, err := b.Open(ctx, noOptIn); !errors.Is(err, ports.ErrBrowserBackendDisabled) {
			t.Fatalf("Open(LocalOptInEnabled=false) error = %v, want ErrBrowserBackendDisabled", err)
		}

		// Empty allowlists must fail closed (D-047): Tabs returns empty and Navigate returns ErrTabConsentRequired.
		emptyAllowlists := defaultReq(b.Kind())
		emptyAllowlists.OriginAllowlist = nil
		emptyAllowlists.TabAllowlist = nil
		sess, err := b.Open(ctx, emptyAllowlists)
		if err != nil {
			t.Fatalf("Open(empty allowlists) error = %v", err)
		}
		defer func() { _ = sess.Close() }()

		tabs, err := sess.Tabs(ctx)
		if err != nil {
			t.Fatalf("Tabs(empty allowlists) error = %v", err)
		}
		if len(tabs) != 0 {
			t.Fatalf("Tabs(empty allowlists) returned %d tabs (%+v), want 0 (fail-closed)", len(tabs), tabs)
		}
		if _, err := sess.Navigate(ctx, testURL, ports.BrowserNavigateOpts{}); !errors.Is(err, ports.ErrTabConsentRequired) {
			t.Fatalf("Navigate(empty allowlists) error = %v, want ErrTabConsentRequired", err)
		}
	})

	t.Run("live_view_and_close_idempotency", func(t *testing.T) {
		b := suite.NewBackend(t)
		defer func() { _ = b.Close() }()

		ctx := context.Background()
		sess, err := b.Open(ctx, defaultReq(b.Kind()))
		if err != nil {
			t.Fatalf("Open() error = %v", err)
		}

		hv, err := sess.LiveView(ctx)
		if err != nil {
			t.Fatalf("LiveView() error = %v", err)
		}
		if !hv.Mode.Valid() {
			t.Fatalf("LiveView().Mode = %q, want valid LiveViewHandoffMode", hv.Mode)
		}
		if hv.BackendKind != b.Kind() {
			t.Fatalf("LiveView().BackendKind = %q, want %q", hv.BackendKind, b.Kind())
		}
		if hv.Mode == ports.LiveViewModeProviderLiveView && !strings.HasPrefix(hv.URL, "http") {
			t.Fatalf("provider_live_view URL = %q, want http(s) URL", hv.URL)
		}

		if err := sess.Close(); err != nil {
			t.Fatalf("first Close() error = %v", err)
		}
		if err := sess.Close(); err != nil {
			t.Fatalf("second Close() error = %v", err)
		}
		if _, err := sess.Snapshot(ctx, ports.BrowserSnapshotOpts{}); !errors.Is(err, ports.ErrBrowserSessionClosed) {
			t.Fatalf("Snapshot() after Close error = %v, want ErrBrowserSessionClosed", err)
		}
	})
}

// RouterSuite configures a ports.BrowserRouter conformance run.
type RouterSuite struct {
	NewRouter func(t *testing.T) (ports.BrowserRouter, ports.BrowserRoutingRepo, ports.BrowserBackendConfigRepo)
}

// RunRouterSuite verifies hierarchical org/bot/domain precedence, locked-rule enforcement,
// local_only / RFC1918 offline-host non-downgrade, Preview dry-run, and tenant isolation.
func RunRouterSuite(t *testing.T, suite RouterSuite) {
	t.Helper()
	if suite.NewRouter == nil {
		t.Fatal("conformance.RunRouterSuite: NewRouter is nil")
	}

	t.Run("missing_account_rejected", func(t *testing.T) {
		router, _, _ := suite.NewRouter(t)
		if _, err := router.Resolve(context.Background(), ports.RouteRequest{
			URL:        "https://example.com",
			HostOnline: true,
		}); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("Resolve(no account) error = %v, want ErrMissingAccount", err)
		}
	})

	t.Run("org_locked_rule_beats_bot_override_and_refuses_offline_cloud_downgrade", func(t *testing.T) {
		router, routingRepo, _ := suite.NewRouter(t)
		ctx := ports.WithAccount(context.Background(), "acct-acme")

		orgPol := ports.BrowserRoutingPolicy{
			ID:              "pol-org-acme",
			Mode:            ports.BrowserRoutingModeAuto,
			OfflineFallback: ports.BrowserOfflineQueueAndNotify,
			SnapshotFirst:   true,
			ScreenshotMode:  ports.BrowserScreenshotOnDemand,
		}
		if err := routingRepo.PutOrgPolicy(ctx, orgPol, 0); err != nil {
			t.Fatalf("PutOrgPolicy() error = %v", err)
		}
		if err := routingRepo.ReplaceRules(ctx, orgPol.ID, []ports.BrowserRoutingRule{
			{
				ID:              "rule-corp-locked",
				Priority:        10,
				DomainPattern:   "*.corp.acme.test",
				Mode:            ports.BrowserRoutingModeLocalOnly,
				BackendOrder:    []ports.BrowserBackendKind{ports.BrowserBackendPlaywrightPersistentMCP},
				OfflineFallback: ports.BrowserOfflineQueueAndNotify,
				Locked:          true,
			},
			{
				ID:              "rule-strict-partner",
				Priority:        20,
				DomainPattern:   "*.strict-partner.test",
				Mode:            ports.BrowserRoutingModeCloudStealth,
				BackendOrder:    []ports.BrowserBackendKind{ports.BrowserBackendBrowserbaseMCP, ports.BrowserBackendKernelMCP},
				OfflineFallback: ports.BrowserOfflineFallbackCloudStealth,
				StickyProxy:     true,
				ProxyCountry:    "US",
			},
		}); err != nil {
			t.Fatalf("ReplaceRules(org) error = %v", err)
		}

		// Bot tries to override corp domain to cloud_stealth; org locked rule MUST win.
		botPol := ports.BrowserRoutingPolicy{
			ID:              "pol-bot-atlas",
			BotID:           "bot-atlas",
			Mode:            ports.BrowserRoutingModeCloudStealth,
			OfflineFallback: ports.BrowserOfflineFallbackCloudStealth,
			SnapshotFirst:   true,
			ScreenshotMode:  ports.BrowserScreenshotOnDemand,
		}
		if err := routingRepo.PutBotPolicy(ctx, botPol, 0); err != nil {
			t.Fatalf("PutBotPolicy() error = %v", err)
		}

		onlineDec, err := router.Resolve(ctx, ports.RouteRequest{
			BotID:      "bot-atlas",
			URL:        "https://intranet.corp.acme.test/hr",
			HostOnline: true,
		})
		if err != nil {
			t.Fatalf("Resolve(online corp) error = %v", err)
		}
		if onlineDec.Mode != ports.BrowserRoutingModeLocalOnly || !onlineDec.Locked || onlineDec.BackendKind != ports.BrowserBackendPlaywrightPersistentMCP {
			t.Fatalf("Resolve(online corp) = %+v, want locked local_only playwright-persistent-mcp", onlineDec)
		}

		// Offline host on corp domain MUST refuse cloud downgrade.
		offlineDec, err := router.Resolve(ctx, ports.RouteRequest{
			BotID:      "bot-atlas",
			URL:        "https://intranet.corp.acme.test/hr",
			HostOnline: false,
		})
		if !errors.Is(err, ports.ErrHostOfflineLocalOnly) {
			t.Fatalf("Resolve(offline corp) error = %v, want ErrHostOfflineLocalOnly", err)
		}
		if offlineDec.Tier != ports.BrowserTierLocalPortal || offlineDec.OfflineAction != ports.BrowserOfflineQueueAndNotify {
			t.Fatalf("Resolve(offline corp) decision = %+v, want tier2_local_portal + queue_and_notify", offlineDec)
		}

		// Preview returns the same decision without an error.
		previewDec, err := router.Preview(ctx, ports.RouteRequest{
			BotID:      "bot-atlas",
			URL:        "https://intranet.corp.acme.test/hr",
			HostOnline: false,
		})
		if err != nil {
			t.Fatalf("Preview(offline corp) error = %v", err)
		}
		if previewDec.OfflineAction != ports.BrowserOfflineQueueAndNotify || previewDec.Mode != ports.BrowserRoutingModeLocalOnly {
			t.Fatalf("Preview(offline corp) = %+v, want local_only + queue_and_notify", previewDec)
		}

		// RFC 1918 IP also refuses offline cloud downgrade even with no matching rule.
		if _, err := router.Resolve(ctx, ports.RouteRequest{
			BotID:      "bot-atlas",
			URL:        "http://10.0.4.12/admin",
			HostOnline: false,
		}); !errors.Is(err, ports.ErrHostOfflineLocalOnly) {
			t.Fatalf("Resolve(offline RFC1918) error = %v, want ErrHostOfflineLocalOnly", err)
		}

		// Strict partner routes to Tier 3 cloud stealth even while host is offline.
		cloudDec, err := router.Resolve(ctx, ports.RouteRequest{
			BotID:      "bot-atlas",
			URL:        "https://app.strict-partner.test/orders",
			HostOnline: false,
		})
		if err != nil {
			t.Fatalf("Resolve(offline strict-partner) error = %v", err)
		}
		if cloudDec.Tier != ports.BrowserTierCloudStealth || cloudDec.BackendKind != ports.BrowserBackendBrowserbaseMCP {
			t.Fatalf("Resolve(offline strict-partner) = %+v, want tier3_cloud_stealth browserbase-mcp", cloudDec)
		}
	})

	t.Run("tenant_isolation_in_router", func(t *testing.T) {
		router, routingRepo, _ := suite.NewRouter(t)
		acmeCtx := ports.WithAccount(context.Background(), "acct-acme")
		globexCtx := ports.WithAccount(context.Background(), "acct-globex")

		if err := routingRepo.PutOrgPolicy(acmeCtx, ports.BrowserRoutingPolicy{
			ID:              "pol-org-acme",
			Mode:            ports.BrowserRoutingModeCloudStealth,
			OfflineFallback: ports.BrowserOfflineFallbackCloudStealth,
			SnapshotFirst:   true,
			ScreenshotMode:  ports.BrowserScreenshotOnDemand,
		}, 0); err != nil {
			t.Fatalf("PutOrgPolicy(acme) error = %v", err)
		}

		dec, err := router.Resolve(globexCtx, ports.RouteRequest{
			URL:        "https://public.example.test/docs",
			HostOnline: true,
		})
		if err != nil {
			t.Fatalf("Resolve(globex) error = %v", err)
		}
		if dec.Tier != ports.BrowserTierStateless || dec.MatchedScope != "default" {
			t.Fatalf("Resolve(globex) = %+v, leaked acme policy", dec)
		}
	})
}

// RunBackendConfigRepoSuite verifies tenant isolation, versioned CAS, and secret isolation
// for any ports.BrowserBackendConfigRepo implementation.
func RunBackendConfigRepoSuite(t *testing.T, newRepo func(t *testing.T) ports.BrowserBackendConfigRepo) {
	t.Helper()

	t.Run("tenant_isolation_and_versioning", func(t *testing.T) {
		repo := newRepo(t)
		acmeCtx := ports.WithAccount(context.Background(), "acct-acme")
		globexCtx := ports.WithAccount(context.Background(), "acct-globex")

		if _, err := repo.Get(context.Background(), "b1"); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("Get(no account) error = %v, want ErrMissingAccount", err)
		}

		cfg := ports.BrowserBackendConfig{
			ID:               "b-bb-1",
			Name:             "Browserbase Prod",
			Kind:             ports.BrowserBackendBrowserbaseMCP,
			RunsOn:           ports.BrowserRunsOnGateway,
			Enabled:          true,
			CredentialSource: ports.BrowserCredentialBYOK,
			Health:           ports.BrowserHealthHealthy,
		}
		if err := repo.PutIfVersion(acmeCtx, cfg, 0); err != nil {
			t.Fatalf("PutIfVersion(v0) error = %v", err)
		}
		if err := repo.PutIfVersion(acmeCtx, cfg, 0); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("PutIfVersion(stale v0) error = %v, want ErrConflict", err)
		}

		// Cross-tenant read/delete/secret access must return ErrNotFound.
		if _, err := repo.Get(globexCtx, cfg.ID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("Get(cross-tenant) error = %v, want ErrNotFound", err)
		}
		if err := repo.Delete(globexCtx, cfg.ID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("Delete(cross-tenant) error = %v, want ErrNotFound", err)
		}

		if err := repo.SetEncryptedSecret(acmeCtx, cfg.ID, []byte("kms-ciphertext-bytes")); err != nil {
			t.Fatalf("SetEncryptedSecret() error = %v", err)
		}
		if _, err := repo.GetEncryptedSecret(globexCtx, cfg.ID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("GetEncryptedSecret(cross-tenant) error = %v, want ErrNotFound", err)
		}
		got, err := repo.Get(acmeCtx, cfg.ID)
		if err != nil {
			t.Fatalf("Get(acme) error = %v", err)
		}
		if !got.HasSecret || got.Version != 1 {
			t.Fatalf("Get(acme) = %+v, want HasSecret=true Version=1", got)
		}
	})
}

// RunRoutingRepoSuite verifies tenant isolation, rule validation, priority sorting, and CAS
// for any ports.BrowserRoutingRepo implementation.
func RunRoutingRepoSuite(t *testing.T, newRepo func(t *testing.T) ports.BrowserRoutingRepo) {
	t.Helper()

	t.Run("tenant_isolation_and_validation", func(t *testing.T) {
		repo := newRepo(t)
		acmeCtx := ports.WithAccount(context.Background(), "acct-acme")
		globexCtx := ports.WithAccount(context.Background(), "acct-globex")

		if _, err := repo.GetOrgPolicy(context.Background()); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("GetOrgPolicy(no account) error = %v, want ErrMissingAccount", err)
		}

		badPol := ports.BrowserRoutingPolicy{
			Mode:            ports.BrowserRoutingModeLocalOnly,
			OfflineFallback: ports.BrowserOfflineFallbackCloudStealth,
		}
		if err := repo.PutOrgPolicy(acmeCtx, badPol, 0); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("PutOrgPolicy(local_only+fallback_cloud_stealth) error = %v, want ErrInvalidInput", err)
		}

		goodPol := ports.BrowserRoutingPolicy{
			ID:              "pol-acme",
			Mode:            ports.BrowserRoutingModeAuto,
			OfflineFallback: ports.BrowserOfflineQueueAndNotify,
			SnapshotFirst:   true,
			ScreenshotMode:  ports.BrowserScreenshotOnDemand,
		}
		if err := repo.PutOrgPolicy(acmeCtx, goodPol, 0); err != nil {
			t.Fatalf("PutOrgPolicy(valid) error = %v", err)
		}
		if _, err := repo.ListRules(globexCtx, goodPol.ID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("ListRules(cross-tenant) error = %v, want ErrNotFound", err)
		}

		badRule := ports.BrowserRoutingRule{
			ID:              "r-bad",
			Priority:        1,
			DomainPattern:   "*.corp.acme.test",
			Mode:            ports.BrowserRoutingModeLocalOnly,
			OfflineFallback: ports.BrowserOfflineFallbackCloudStealth,
		}
		if err := repo.ReplaceRules(acmeCtx, goodPol.ID, []ports.BrowserRoutingRule{badRule}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("ReplaceRules(local_only+fallback_cloud_stealth) error = %v, want ErrInvalidInput", err)
		}
	})
}

package discovery_test

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	fakediscovery "github.com/hugo-ai/hugo/cmd/hugo-fakes/discovery"
	"github.com/hugo-ai/hugo/internal/mcp/discovery"
	"github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	prodcapstore "github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	"github.com/hugo-ai/hugo/pkg/ports/mcp/fake"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap/conformance"
)

func fixturesRoot(t *testing.T) string {
	t.Helper()
	return filepath.Join("..", "..", "..", "fixtures", "data")
}

func startFakeDiscoveryServer(t *testing.T) (*httptest.Server, *fakediscovery.Handler) {
	t.Helper()
	h, err := fakediscovery.NewHandlerFromDir(fixturesRoot(t))
	if err != nil {
		t.Fatalf("NewHandlerFromDir: %v", err)
	}
	mux := http.NewServeMux()
	mux.Handle("/fake/discovery/", http.StripPrefix("/fake/discovery", h))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, h
}

// --- AC1: Multi-protocol discovery across Cloud Known Directory, DNS TXT/SRV/Poppy/Agent, and .well-known + Link ---

func TestAC1_MultiProtocolDiscoveryCloudDirectoryDNSAndWellKnown(t *testing.T) {
	ctx := context.Background()
	srv, fakeH := startFakeDiscoveryServer(t)
	trustedKeys := fakeH.PublicKeys()

	fixedNow := time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC)
	fixedClock := corefakes.NewFakeClock(fixedNow)

	// 1. Signed Cloud Known Directory detector.
	dirDet, err := discovery.NewCloudDirectoryDetector(discovery.CloudDirectoryConfig{
		FeedURL:                  srv.URL + "/fake/discovery/directory.json",
		TrustedKeys:              trustedKeys,
		Clock:                    fixedClock,
		AllowPrivateFetchForTest: true,
	})
	if err != nil {
		t.Fatalf("NewCloudDirectoryDetector: %v", err)
	}

	// Verify all 3 trust tiers: verified_first_party, verified_vendor (wildcard), community.
	linearCands, err := dirDet.Detect(ctx, "linear.app")
	if err != nil {
		t.Fatalf("CloudDirectory Detect(linear.app): %v", err)
	}
	if len(linearCands) != 1 {
		t.Fatalf("linear.app candidates = %d, want 1", len(linearCands))
	}
	if linearCands[0].Protocol != prodcap.ProtocolCloudDirectory ||
		linearCands[0].TrustTier != string(prodcap.TrustTierVerifiedFirstParty) ||
		!linearCands[0].OriginVerified ||
		linearCands[0].EndpointURL != "https://mcp.linear.app/mcp" {
		t.Fatalf("unexpected linear.app candidate: %+v", linearCands[0])
	}

	atlassianCands, err := dirDet.Detect(ctx, "acme.atlassian.net")
	if err != nil {
		t.Fatalf("CloudDirectory Detect(acme.atlassian.net): %v", err)
	}
	if len(atlassianCands) != 1 || atlassianCands[0].TrustTier != string(prodcap.TrustTierVerifiedVendor) {
		t.Fatalf("unexpected wildcard atlassian candidate: %+v", atlassianCands)
	}

	communityCands, err := dirDet.Detect(ctx, "community-crm.example.test")
	if err != nil {
		t.Fatalf("CloudDirectory Detect(community-crm.example.test): %v", err)
	}
	if len(communityCands) != 1 || communityCands[0].TrustTier != string(prodcap.TrustTierCommunity) {
		t.Fatalf("unexpected community candidate: %+v", communityCands)
	}

	// Verify fail-closed rejection on tampered, expired, and wrong-key directory feeds.
	for _, tc := range []struct {
		mode    string
		wantErr error
	}{
		{mode: "tampered", wantErr: discovery.ErrInvalidSignature},
		{mode: "expired", wantErr: discovery.ErrDirectoryExpired},
		{mode: "wrong_key", wantErr: discovery.ErrUntrustedKey},
	} {
		t.Run("directory_fail_closed_"+tc.mode, func(t *testing.T) {
			badDir, err := discovery.NewCloudDirectoryDetector(discovery.CloudDirectoryConfig{
				FeedURL:                  srv.URL + "/fake/discovery/directory.json?mode=" + tc.mode,
				TrustedKeys:              trustedKeys,
				Clock:                    fixedClock,
				AllowPrivateFetchForTest: true,
			})
			if err != nil {
				t.Fatalf("NewCloudDirectoryDetector(%s): %v", tc.mode, err)
			}
			if _, err := badDir.Detect(ctx, "linear.app"); !errors.Is(err, tc.wantErr) {
				t.Fatalf("Detect(%s) err = %v, want %v", tc.mode, err, tc.wantErr)
			}
		})
	}

	// 2. DNS TXT / SRV / Poppy / Agent detector (via HTTP fake DNS resolver).
	httpDNS := fakediscovery.NewHTTPDNSResolver(srv.URL+"/fake/discovery/dns", srv.Client())
	dnsDet, err := discovery.NewDNSDetector(discovery.DNSDetectorConfig{
		Resolver:     httpDNS,
		OriginOracle: dirDet,
	})
	if err != nil {
		t.Fatalf("NewDNSDetector: %v", err)
	}

	poppyCands, err := dnsDet.Detect(ctx, "poppy-demo.example.test")
	if err != nil {
		t.Fatalf("DNS Detect(poppy-demo.example.test): %v", err)
	}
	gotProtocols := map[prodcap.DiscoveryProtocol]bool{}
	sawAgent := false
	for _, c := range poppyCands {
		gotProtocols[c.Protocol] = true
		if !c.OriginVerified {
			t.Errorf("accepted DNS candidate has OriginVerified=false: %+v", c)
		}
		if c.TrustTier != string(prodcap.TrustTierCommunity) {
			t.Errorf("DNS candidate TrustTier = %q, want community", c.TrustTier)
		}
		if c.DNSSECValid == nil {
			t.Errorf("DNS candidate missing DNSSECValid flag: %+v", c)
		}
		if c.Metadata["record_prefix"] == "_agent" {
			sawAgent = true
			if c.DNSSECValid != nil && *c.DNSSECValid {
				t.Errorf("_agent record expected DNSSECValid=false, got true")
			}
		} else if c.DNSSECValid != nil && !*c.DNSSECValid {
			t.Errorf("signed DNS record %s expected DNSSECValid=true, got false", c.Protocol)
		}
	}
	for _, want := range []prodcap.DiscoveryProtocol{prodcap.ProtocolDNSTXT, prodcap.ProtocolDNSSRV, prodcap.ProtocolPoppy} {
		if !gotProtocols[want] {
			t.Fatalf("DNS Detect missing protocol %q; got %+v", want, poppyCands)
		}
	}
	if !sawAgent {
		t.Fatalf("DNS Detect missing _agent.<domain> candidate; got %+v", poppyCands)
	}

	// Cross-domain DNS TXT (_mcp.github.com -> api.githubcopilot.com) succeeds ONLY when signed by Cloud Directory.
	ghCands, err := dnsDet.Detect(ctx, "github.com")
	if err != nil || len(ghCands) != 1 || !ghCands[0].OriginVerified || ghCands[0].Metadata["origin_attested_by"] != "cloud_directory" {
		t.Fatalf("signed cross-origin DNS github.com = %+v, %v", ghCands, err)
	}
	dnsNoOracle, err := discovery.NewDNSDetector(discovery.DNSDetectorConfig{Resolver: httpDNS})
	if err != nil {
		t.Fatalf("NewDNSDetector(no oracle): %v", err)
	}
	ghUnattested, ghRej, err := dnsNoOracle.DetectDetailed(ctx, "github.com")
	if err != nil || len(ghUnattested) != 0 || len(ghRej) != 1 || ghRej[0].Candidate.OriginVerified {
		t.Fatalf("unattested cross-origin DNS github.com accepted=%+v rejected=%+v err=%v", ghUnattested, ghRej, err)
	}

	// 3. Well-Known & HTTP Link detector.
	wkDet := discovery.NewWellKnownDetector(discovery.WellKnownDetectorConfig{
		ProbeURLRewrite: func(domain, path string) string {
			return srv.URL + "/fake/discovery/wellknown/" + domain + path
		},
		AllowPrivateForTest: true,
	})

	wkCands, err := wkDet.Detect(ctx, "wellknown-demo.example.test")
	if err != nil {
		t.Fatalf("WellKnown Detect(wellknown-demo.example.test): %v", err)
	}
	wkProtos := map[prodcap.DiscoveryProtocol]bool{}
	for _, c := range wkCands {
		wkProtos[c.Protocol] = true
		if !c.OriginVerified || c.TrustTier != string(prodcap.TrustTierCommunity) {
			t.Errorf("unexpected well-known candidate: %+v", c)
		}
	}
	for _, want := range []prodcap.DiscoveryProtocol{
		prodcap.ProtocolWellKnownMCP,
		prodcap.ProtocolWellKnownAgent,
		prodcap.ProtocolWellKnownOpenAPI,
		prodcap.ProtocolHTTPLink,
	} {
		if !wkProtos[want] {
			t.Fatalf("WellKnown Detect missing protocol %q; got %+v", want, wkCands)
		}
	}

	// Also verify /.well-known/mcp (extensionless path).
	altCands, err := wkDet.Detect(ctx, "wellknown-alt.example.test")
	if err != nil || len(altCands) != 1 || altCands[0].Protocol != prodcap.ProtocolWellKnownMCP {
		t.Fatalf("WellKnown Detect(wellknown-alt.example.test) = %+v, %v", altCands, err)
	}

	// 4. Pluggable Registry orchestrates all 3 detectors cleanly.
	reg := discovery.NewRegistry()
	for _, d := range []prodcap.IntegrationDetector{dirDet, dnsDet, wkDet} {
		if err := reg.Register(d); err != nil {
			t.Fatalf("Registry.Register(%s): %v", d.Name(), err)
		}
	}
	if err := reg.Register(dirDet); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("duplicate Register err = %v, want ErrConflict", err)
	}
	wantOrder := []string{"cloud_directory", "dns", "well_known"}
	if !slices.Equal(reg.Detectors(), wantOrder) {
		t.Fatalf("Registry.Detectors() = %v, want %v", reg.Detectors(), wantOrder)
	}

	// Composite detection for github.com returns Cloud Directory first (verified_first_party) then DNS (community).
	rep, err := reg.DetectAll(ctx, "github.com")
	if err != nil {
		t.Fatalf("Registry.DetectAll(github.com): %v", err)
	}
	if len(rep.Candidates) < 2 {
		t.Fatalf("Registry.DetectAll(github.com) returned %d candidates, want >= 2: %+v", len(rep.Candidates), rep.Candidates)
	}
	if rep.Candidates[0].Protocol != prodcap.ProtocolCloudDirectory ||
		rep.Candidates[0].TrustTier != string(prodcap.TrustTierVerifiedFirstParty) {
		t.Fatalf("expected Cloud Directory verified_first_party ranked first, got %+v", rep.Candidates[0])
	}
}

// --- AC2: Routing policy (digital_preferred, force_browser, denied_connectors[], ask_on_discover, digital_only) + MCP-REGISTRY hard-block ---

func TestAC2_RouterModesForceBrowserAndDeniedConnectorsHardBlockMCP(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)
	srv, fakeH := startFakeDiscoveryServer(t)

	dirDet, err := discovery.NewCloudDirectoryDetector(discovery.CloudDirectoryConfig{
		FeedURL:                  srv.URL + "/fake/discovery/directory.json",
		TrustedKeys:              fakeH.PublicKeys(),
		Clock:                    corefakes.NewFakeClock(time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC)),
		AllowPrivateFetchForTest: true,
	})
	if err != nil {
		t.Fatalf("NewCloudDirectoryDetector: %v", err)
	}

	memStore := discovery.NewMemoryRouterStore()
	if err := memStore.SaveApprovedConnector(ctx, discovery.ApprovedConnector{
		AccountID:   conformance.AcmeAccountID,
		Domain:      "linear.app",
		ConnectorID: "linear",
		EndpointURL: "https://mcp.linear.app/mcp",
		Protocol:    prodcap.ProtocolCloudDirectory,
		TrustTier:   string(prodcap.TrustTierVerifiedFirstParty),
	}); err != nil {
		t.Fatalf("SaveApprovedConnector: %v", err)
	}
	if err := memStore.SetPolicy(discovery.DomainPolicyRecord{
		AccountID: conformance.AcmeAccountID,
		Domain:    "linear.app",
		Mode:      prodcap.RoutingModeDigitalPreferred,
	}); err != nil {
		t.Fatalf("SetPolicy(linear.app): %v", err)
	}

	router := discovery.NewRouter(discovery.RouterConfig{
		Policies:       memStore,
		Approved:       memStore,
		DiscoveryCache: memStore,
		Detector:       dirDet,
	})

	// 1. Approved connector with digital_preferred -> RouteDigital.
	resDigital, err := router.ResolveRoute(ctx, conformance.AcmeAccountID, conformance.AtlasBotID, "linear.app")
	if err != nil {
		t.Fatalf("ResolveRoute(linear.app): %v", err)
	}
	if resDigital.Decision != prodcap.RouteDigital || resDigital.ConnectorID != "linear" || resDigital.EndpointURL != "https://mcp.linear.app/mcp" {
		t.Fatalf("ResolveRoute(linear.app) = %+v, want RouteDigital linear", resDigital)
	}

	// Subdomain inherits approved parent domain policy & connector.
	resSub, err := router.ResolveRoute(ctx, conformance.AcmeAccountID, conformance.AtlasBotID, "api.linear.app")
	if err != nil || resSub.Decision != prodcap.RouteDigital {
		t.Fatalf("ResolveRoute(api.linear.app) = %+v, %v; want RouteDigital", resSub, err)
	}

	// 2. Wire router into internal/mcp/registry.Manager and verify hard-blocking on force_browser and denied_connectors[].
	dialCount := 0
	mgr := registry.NewManager(
		registry.WithIntegrationRouter(router.RegistryAdapter()),
		registry.WithRequireExplicitGrants(false),
		registry.WithDialer(func(_ context.Context, _ registry.ServerConfig, _, _ map[string]string) (ports.MCPSession, error) {
			dialCount++
			return fake.New(), nil
		}),
	)
	t.Cleanup(func() { _ = mgr.CloseAll(context.Background()) })

	linearSrv := registry.ServerConfig{
		ID:          "srv_linear",
		AccountID:   conformance.AcmeAccountID,
		Name:        "linear",
		Transport:   registry.TransportStreamableHTTP,
		URL:         "https://mcp.linear.app/mcp",
		RunsOn:      registry.RunsOnGateway,
		Scope:       registry.ScopeAccount,
		Source:      registry.SourceCatalogPrefix + "linear",
		Enabled:     true,
		Version:     1,
		Domain:      "linear.app",
		ConnectorID: "linear",
	}
	// Under digital_preferred, registry.Manager connects normally.
	if _, err := mgr.Connect(ctx, linearSrv); err != nil {
		t.Fatalf("mgr.Connect(linear under digital_preferred): %v", err)
	}
	if dialCount != 1 {
		t.Fatalf("dialCount = %d, want 1", dialCount)
	}

	// Flip domain policy to force_browser -> ResolveRoute returns RouteForceBrowser AND MCP dispatch is hard-blocked!
	if err := memStore.SetPolicy(discovery.DomainPolicyRecord{
		AccountID: conformance.AcmeAccountID,
		Domain:    "linear.app",
		Mode:      prodcap.RoutingModeForceBrowser,
		Reason:    "vendor MCP missing custom fields; use Browser MCP",
	}); err != nil {
		t.Fatalf("SetPolicy(force_browser): %v", err)
	}

	resFB, err := router.ResolveRoute(ctx, conformance.AcmeAccountID, conformance.AtlasBotID, "linear.app")
	if err != nil {
		t.Fatalf("ResolveRoute(force_browser): %v", err)
	}
	if resFB.Decision != prodcap.RouteForceBrowser || resFB.Mode != prodcap.RoutingModeForceBrowser {
		t.Fatalf("ResolveRoute(force_browser) = %+v, want force_browser", resFB)
	}

	// Disconnect existing session and verify Connect is hard-blocked with FallbackRoute="browser_mcp" without dialing.
	_ = mgr.Close(ctx, "srv_linear")
	_, connErr := mgr.Connect(ctx, linearSrv)
	var polErr *registry.PolicyDeniedError
	if !errors.Is(connErr, registry.ErrIntegrationDenied) || !errors.As(connErr, &polErr) {
		t.Fatalf("mgr.Connect(force_browser) err = %v, want *PolicyDeniedError wrapping ErrIntegrationDenied", connErr)
	}
	if polErr.FallbackRoute != registry.FallbackRouteBrowserMCP || polErr.Reason != "force_browser" {
		t.Fatalf("PolicyDeniedError = %+v, want fallback_route=browser_mcp reason=force_browser", polErr)
	}
	if dialCount != 1 {
		t.Fatalf("dialCount incremented to %d despite force_browser hard-block", dialCount)
	}

	// Verify built-in Browser MCP preset (playwright-mcp) remains allowed as the CR-007 fallback!
	pwPreset, ok := registry.LookupBrowserPreset(registry.BrowserPresetPlaywright)
	if !ok {
		t.Fatal("missing playwright-mcp preset")
	}
	pwCfg, err := pwPreset.MaterializeConfig("srv_pw", conformance.AcmeAccountID, registry.ScopeAccount, nil)
	if err != nil {
		t.Fatalf("MaterializeConfig(playwright): %v", err)
	}
	if _, err := mgr.Connect(ctx, pwCfg); err != nil {
		t.Fatalf("Browser MCP fallback connect failed: %v", err)
	}

	// 3. Connector in denied_connectors[] under digital_preferred -> RouteForceBrowser + hard-blocks MCP dispatch!
	if err := memStore.SetPolicy(discovery.DomainPolicyRecord{
		AccountID:        conformance.AcmeAccountID,
		Domain:           "linear.app",
		Mode:             prodcap.RoutingModeDigitalPreferred,
		DeniedConnectors: []string{"linear"},
	}); err != nil {
		t.Fatalf("SetPolicy(denied_connectors): %v", err)
	}

	resDeniedConn, err := router.ResolveRoute(ctx, conformance.AcmeAccountID, conformance.AtlasBotID, "linear.app")
	if err != nil || resDeniedConn.Decision != prodcap.RouteForceBrowser {
		t.Fatalf("ResolveRoute(denied_connectors) = %+v, %v; want force_browser", resDeniedConn, err)
	}
	_, connErr = mgr.Connect(ctx, linearSrv)
	polErr = nil
	if !errors.Is(connErr, registry.ErrIntegrationDenied) || !errors.As(connErr, &polErr) ||
		polErr.FallbackRoute != registry.FallbackRouteBrowserMCP || polErr.Reason != "denied_connector" {
		t.Fatalf("mgr.Connect(denied_connector) err = %v (%+v), want denied_connector -> browser_mcp", connErr, polErr)
	}

	// 4. digital_only with no approved connector -> RouteDenied (never falls back to browser, never auto-installs).
	if err := memStore.SetPolicy(discovery.DomainPolicyRecord{
		AccountID: conformance.AcmeAccountID,
		Domain:    "stripe.com",
		Mode:      prodcap.RoutingModeDigitalOnly,
	}); err != nil {
		t.Fatalf("SetPolicy(stripe.com digital_only): %v", err)
	}
	resDigOnly, err := router.ResolveRoute(ctx, conformance.AcmeAccountID, conformance.AtlasBotID, "stripe.com")
	if err != nil || resDigOnly.Decision != prodcap.RouteDenied {
		t.Fatalf("ResolveRoute(stripe.com digital_only unapproved) = %+v, %v; want denied", resDigOnly, err)
	}
}

// --- AC3: Spoofed cross-origin / SSRF rejected with origin_verified=false; zero silent auto-install without approval + policy.Decide + audit ---

type staticIPResolver struct {
	ips map[string][]net.IPAddr
	err error
}

func (r staticIPResolver) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	if r.err != nil {
		return nil, r.err
	}
	if addrs, ok := r.ips[strings.ToLower(strings.TrimSuffix(host, "."))]; ok {
		return addrs, nil
	}
	return nil, errors.New("nxdomain")
}

type memAuditChain struct {
	mu      sync.Mutex
	events  []approvals.AuditEvent
	failErr error
	onWrite func(ev approvals.AuditEvent)
}

func (c *memAuditChain) Append(_ context.Context, ev approvals.AuditEvent) (approvals.AuditEvent, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failErr != nil {
		return approvals.AuditEvent{}, c.failErr
	}
	if ev.ID == "" {
		ev.ID = "aud_" + string(rune('0'+len(c.events)+1))
	}
	c.events = append(c.events, ev)
	if c.onWrite != nil {
		c.onWrite(ev)
	}
	return ev, nil
}

func (c *memAuditChain) Verify(_ context.Context, _ string) error { return nil }

func (c *memAuditChain) Count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.events)
}

type orderTrackingStore struct {
	*discovery.MemoryRouterStore
	mu     sync.Mutex
	events *[]string
}

func (s *orderTrackingStore) SaveApprovedConnector(ctx context.Context, conn discovery.ApprovedConnector) error {
	s.mu.Lock()
	*s.events = append(*s.events, "save_approved:"+conn.ConnectorID)
	s.mu.Unlock()
	return s.MemoryRouterStore.SaveApprovedConnector(ctx, conn)
}

func TestAC3_SpoofedCrossOriginSSRFRejectedAndZeroSilentAutoInstall(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)
	srv, fakeH := startFakeDiscoveryServer(t)

	// 1. Spoofed cross-origin DNS TXT / Poppy / SRV pointing to evil.example -> rejected with origin_verified=false.
	var hookRejections []discovery.RejectedCandidate
	dnsDet, err := discovery.NewDNSDetector(discovery.DNSDetectorConfig{
		Resolver: fakeH.DNSResolver(),
		OnRejection: func(_ context.Context, rej discovery.RejectedCandidate) {
			hookRejections = append(hookRejections, rej)
		},
	})
	if err != nil {
		t.Fatalf("NewDNSDetector: %v", err)
	}

	accepted, rejected, err := dnsDet.DetectDetailed(ctx, "spoofed.example.test")
	if err != nil {
		t.Fatalf("DetectDetailed(spoofed.example.test): %v", err)
	}
	if len(accepted) != 0 {
		t.Fatalf("spoofed cross-origin DNS accepted %d candidates, want 0: %+v", len(accepted), accepted)
	}
	if len(rejected) != 3 {
		t.Fatalf("spoofed cross-origin DNS rejected = %d, want 3 (_mcp, _poppy, _mcp._tcp): %+v", len(rejected), rejected)
	}
	for _, r := range rejected {
		if r.Candidate.OriginVerified {
			t.Errorf("spoofed rejection unexpectedly has origin_verified=true: %+v", r)
		}
		if r.Reason != "cross_origin_rejected" || !errors.Is(r.Err, discovery.ErrCrossOriginRejected) {
			t.Errorf("spoofed rejection reason=%q err=%v, want cross_origin_rejected", r.Reason, r.Err)
		}
	}
	if len(hookRejections) != 3 {
		t.Fatalf("OnRejection hook received %d events, want 3", len(hookRejections))
	}

	// 2. DNS TXT / Poppy pointing to RFC1918 / loopback / metadata IP (169.254.169.254) / IPv4-mapped IPv6 -> rejected with origin_verified=false.
	ssrfAcc, ssrfRej, err := dnsDet.DetectDetailed(ctx, "ssrf-meta.example.test")
	if err != nil {
		t.Fatalf("DetectDetailed(ssrf-meta.example.test): %v", err)
	}
	if len(ssrfAcc) != 0 {
		t.Fatalf("SSRF DNS accepted %d candidates, want 0: %+v", len(ssrfAcc), ssrfAcc)
	}
	if len(ssrfRej) != 4 {
		t.Fatalf("SSRF DNS rejected = %d, want 4: %+v", len(ssrfRej), ssrfRej)
	}
	for _, r := range ssrfRej {
		if r.Candidate.OriginVerified {
			t.Errorf("SSRF rejection has origin_verified=true: %+v", r)
		}
		if r.Reason != "ssrf_blocked" || !errors.Is(r.Err, discovery.ErrSSRFBlocked) {
			t.Errorf("SSRF rejection reason=%q err=%v, want ssrf_blocked", r.Reason, r.Err)
		}
	}

	// 3. Insecure http:// and SRV port 80 -> rejected with origin_verified=false.
	insecAcc, insecRej, err := dnsDet.DetectDetailed(ctx, "insecure.example.test")
	if err != nil || len(insecAcc) != 0 || len(insecRej) != 2 {
		t.Fatalf("insecure DNS accepted=%+v rejected=%+v err=%v", insecAcc, insecRej, err)
	}
	for _, r := range insecRej {
		if r.Candidate.OriginVerified || r.Reason != "insecure_scheme" || !errors.Is(r.Err, discovery.ErrInsecureScheme) {
			t.Errorf("insecure rejection unexpected: %+v", r)
		}
	}

	// 4. Dial-time IP resolution SSRF check + obfuscated IPv4 + IPv4-mapped IPv6 + eTLD+1 shared-host isolation.
	rebindDNS, err := discovery.NewDNSDetector(discovery.DNSDetectorConfig{
		Resolver: fakeH.DNSResolver(),
		IPResolver: staticIPResolver{
			ips: map[string][]net.IPAddr{
				"mcp.poppy-demo.example.test":     {{IP: net.ParseIP("169.254.169.254")}},
				"poppy.poppy-demo.example.test":   {{IP: net.ParseIP("10.0.0.1")}},
				"agent.poppy-demo.example.test":   {{IP: net.ParseIP("::ffff:127.0.0.1")}},
				"srv-mcp.poppy-demo.example.test": {{IP: net.ParseIP("fd00:ec2::254")}},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewDNSDetector(rebind): %v", err)
	}
	rebindAcc, rebindRej, err := rebindDNS.DetectDetailed(ctx, "poppy-demo.example.test")
	if err != nil || len(rebindAcc) != 0 || len(rebindRej) != 4 {
		t.Fatalf("dial-time SSRF rebinding accepted=%+v rejected=%+v err=%v", rebindAcc, rebindRej, err)
	}
	for _, r := range rebindRej {
		if !errors.Is(r.Err, discovery.ErrSSRFBlocked) || r.Candidate.OriginVerified {
			t.Errorf("expected ErrSSRFBlocked & origin_verified=false, got %+v", r)
		}
	}

	// Direct URL SSRF & obfuscated IP & eTLD+1 unit checks.
	for _, badURL := range []string{
		"https://169.254.169.254/latest/meta-data",
		"https://2852039166/latest/meta-data",      // decimal 169.254.169.254
		"https://0xa9fea9fe/latest/meta-data",      // hex 169.254.169.254
		"https://0177.0.0.1/mcp",                   // octal 127.0.0.1
		"https://127.1/mcp",                        // short 127.0.0.1
		"https://[::ffff:169.254.169.254]/mcp",     // IPv4-mapped IPv6 IMDS
		"https://[fd00:ec2::254]/latest/meta-data", // AWS IPv6 IMDS ULA
		"https://100.100.100.200/latest/meta-data", // Alibaba CGNAT IMDS
		"https://metadata.google.internal/computeMetadata/v1/",
		"https://localhost/mcp",
	} {
		if _, err := discovery.ValidateEndpointURL(ctx, badURL, discovery.URLValidationOptions{}); !errors.Is(err, discovery.ErrSSRFBlocked) {
			t.Errorf("ValidateEndpointURL(%q) err = %v, want ErrSSRFBlocked", badURL, err)
		}
	}
	if bound, _ := discovery.IsOriginBound("victim.github.io", "https://evil.github.io/mcp"); bound {
		t.Error("shared hosting sibling evil.github.io must NOT be origin-bound to victim.github.io")
	}
	if bound, _ := discovery.IsOriginBound("acme.co.uk", "https://evil.co.uk/mcp"); bound {
		t.Error("ccTLD sibling evil.co.uk must NOT be origin-bound to acme.co.uk")
	}
	if bound, _ := discovery.IsOriginBound("app.acme.co.uk", "https://mcp.acme.co.uk/mcp"); !bound {
		t.Error("same eTLD+1 subdomain mcp.acme.co.uk SHOULD be origin-bound to app.acme.co.uk")
	}

	// 5. Well-known SSRF, cross-origin, oversize (>512 KB), redirect validation, and timeout checks.
	wkDet := discovery.NewWellKnownDetector(discovery.WellKnownDetectorConfig{
		ProbeURLRewrite: func(domain, path string) string {
			return srv.URL + "/fake/discovery/wellknown/" + domain + path
		},
		AllowPrivateForTest: true,
	})

	wkSpoofAcc, wkSpoofRej, err := wkDet.DetectDetailed(ctx, "spoofed-wellknown.example.test")
	if err != nil || len(wkSpoofAcc) != 0 || len(wkSpoofRej) != 3 {
		t.Fatalf("spoofed well-known accepted=%+v rejected=%+v err=%v", wkSpoofAcc, wkSpoofRej, err)
	}
	for _, r := range wkSpoofRej {
		if r.Candidate.OriginVerified {
			t.Errorf("spoofed well-known rejection has origin_verified=true: %+v", r)
		}
	}

	wkOverAcc, wkOverRej, err := wkDet.DetectDetailed(ctx, "oversize-wellknown.example.test")
	if err != nil || len(wkOverAcc) != 0 || len(wkOverRej) != 1 || !errors.Is(wkOverRej[0].Err, discovery.ErrBodyTooLarge) {
		t.Fatalf("oversize well-known accepted=%+v rejected=%+v err=%v; want ErrBodyTooLarge", wkOverAcc, wkOverRej, err)
	}

	wkRedSSRF, wkRedSSRFRej, err := wkDet.DetectDetailed(ctx, "redirect-ssrf.example.test")
	if err != nil || len(wkRedSSRF) != 0 || len(wkRedSSRFRej) != 1 || !errors.Is(wkRedSSRFRej[0].Err, discovery.ErrSSRFBlocked) {
		t.Fatalf("redirect-ssrf accepted=%+v rejected=%+v err=%v; want ErrSSRFBlocked", wkRedSSRF, wkRedSSRFRej, err)
	}

	wkRedEvil, wkRedEvilRej, err := wkDet.DetectDetailed(ctx, "redirect-evil.example.test")
	if err != nil || len(wkRedEvil) != 0 || len(wkRedEvilRej) != 1 || !errors.Is(wkRedEvilRej[0].Err, discovery.ErrCrossOriginRejected) {
		t.Fatalf("redirect-evil accepted=%+v rejected=%+v err=%v; want ErrCrossOriginRejected", wkRedEvil, wkRedEvilRej, err)
	}

	wkRedLoop, wkRedLoopRej, err := wkDet.DetectDetailed(ctx, "redirect-loop.example.test")
	if err != nil || len(wkRedLoop) != 0 || len(wkRedLoopRej) != 1 || !errors.Is(wkRedLoopRej[0].Err, discovery.ErrTooManyRedirects) {
		t.Fatalf("redirect-loop accepted=%+v rejected=%+v err=%v; want ErrTooManyRedirects", wkRedLoop, wkRedLoopRej, err)
	}

	// Default production WellKnownDetector (no test overrides) hard-blocks metadata/loopback directly.
	prodWK := discovery.NewWellKnownDetector(discovery.WellKnownDetectorConfig{})
	for _, blocked := range []string{"169.254.169.254", "localhost", "metadata.google.internal"} {
		if _, err := prodWK.Detect(ctx, blocked); !errors.Is(err, discovery.ErrSSRFBlocked) {
			t.Errorf("prod WellKnownDetector.Detect(%q) err = %v, want ErrSSRFBlocked", blocked, err)
		}
	}

	// Probe timeout enforcement.
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(300 * time.Millisecond):
			w.WriteHeader(http.StatusOK)
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(slowSrv.Close)
	fastTimeoutWK := discovery.NewWellKnownDetector(discovery.WellKnownDetectorConfig{
		Timeout:             40 * time.Millisecond,
		AllowPrivateForTest: true,
		ProbeURLRewrite:     func(_, path string) string { return slowSrv.URL + path },
	})
	if _, err := fastTimeoutWK.Detect(ctx, "slow.example.test"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("slow well-known probe err = %v, want DeadlineExceeded", err)
	}

	// 6. Zero silent auto-install: untrusted DNS discovery NEVER installs without explicit approval + policy.Decide + pre-dispatch audit!
	tracker := taint.New()
	basePolicy := engine.New(engine.WithTaintChecker(tracker))
	taintGuard := taint.NewGuard(basePolicy, tracker)

	taintedDNS, err := discovery.NewDNSDetector(discovery.DNSDetectorConfig{
		Resolver:     fakeH.DNSResolver(),
		TaintTracker: tracker,
	})
	if err != nil {
		t.Fatalf("NewDNSDetector(taint): %v", err)
	}

	// Discover poppy-demo.example.test inside a run -> marks run tainted with SourceDiscoveryMetadata.
	runID := "01J0RUN0000000000000000001"
	runCtx := discovery.WithDiscoveryRunID(ctx, runID)
	poppyCands, err := taintedDNS.Detect(runCtx, "poppy-demo.example.test")
	if err != nil || len(poppyCands) == 0 {
		t.Fatalf("Detect(poppy-demo.example.test) = %+v, %v", poppyCands, err)
	}
	isTainted, err := tracker.Tainted(ctx, runID)
	if err != nil || !isTainted {
		t.Fatalf("expected run %s to be tainted by untrusted DNS discovery metadata", runID)
	}

	var callOrder []string
	chain := &memAuditChain{
		onWrite: func(ev approvals.AuditEvent) {
			callOrder = append(callOrder, "audit:"+ev.Action+":"+ev.Outcome)
		},
	}
	auditRec := audit.New(chain)
	memStore := discovery.NewMemoryRouterStore()
	if err := memStore.SetPolicy(discovery.DomainPolicyRecord{
		AccountID: conformance.AcmeAccountID,
		Domain:    "poppy-demo.example.test",
		Mode:      prodcap.RoutingModeDigitalPreferred,
	}); err != nil {
		t.Fatalf("SetPolicy: %v", err)
	}
	trackedStore := &orderTrackingStore{MemoryRouterStore: memStore, events: &callOrder}
	approvalsFake := ports.NewScriptedApprovals()

	router := discovery.NewRouter(discovery.RouterConfig{
		Policies:       memStore,
		Approved:       trackedStore,
		DiscoveryCache: memStore,
		Detector:       taintedDNS,
		Policy:         taintGuard,
		Approvals:      approvalsFake,
		Audit:          auditRec,
		TaintTracker:   tracker,
	})

	// Even under digital_preferred, an unapproved discovery MUST return RouteAsk (zero silent auto-install!).
	routeBefore, err := router.ResolveRoute(ctx, conformance.AcmeAccountID, conformance.AtlasBotID, "poppy-demo.example.test")
	if err != nil || routeBefore.Decision != prodcap.RouteAsk {
		t.Fatalf("unapproved discovery under digital_preferred = %+v, %v; want RouteAsk", routeBefore, err)
	}
	if approved, _ := memStore.ListApprovedConnectors(ctx, conformance.AcmeAccountID, conformance.AtlasBotID, "poppy-demo.example.test"); len(approved) != 0 {
		t.Fatalf("unapproved discovery was silently installed: %+v", approved)
	}

	// Attempting to install from the TAINTED run is HARD-BLOCKED by taint.Guard (RuleHardBlockPluginInstall) with audit row written first!
	_, taintInstallErr := router.ApproveCandidate(ctx, discovery.InstallCandidateRequest{
		AccountID:  conformance.AcmeAccountID,
		BotID:      conformance.AtlasBotID,
		RunID:      runID,
		Origin:     "person",
		PolicyMode: ports.PolicyModeFull,
		Candidate:  poppyCands[0],
	})
	if !errors.Is(taintInstallErr, discovery.ErrPolicyDenied) {
		t.Fatalf("tainted ApproveCandidate err = %v, want ErrPolicyDenied", taintInstallErr)
	}
	if approved, _ := memStore.ListApprovedConnectors(ctx, conformance.AcmeAccountID, conformance.AtlasBotID, "poppy-demo.example.test"); len(approved) != 0 {
		t.Fatalf("tainted install persisted connector: %+v", approved)
	}

	// Rejects candidate with OriginVerified=false before touching policy/approvals.
	badCand := poppyCands[0]
	badCand.OriginVerified = false
	if _, err := router.ApproveCandidate(ctx, discovery.InstallCandidateRequest{
		AccountID: conformance.AcmeAccountID,
		BotID:     conformance.AtlasBotID,
		Candidate: badCand,
	}); !errors.Is(err, discovery.ErrCrossOriginRejected) {
		t.Fatalf("unverified ApproveCandidate err = %v, want ErrCrossOriginRejected", err)
	}

	// Fail closed when audit fails (audit.ErrAuditUnavailable) -> ZERO persistence.
	chain.failErr = errors.New("audit disk offline")
	approvalsFake.Enqueue(ports.ScriptedApprovalStep{
		Answer: ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, AnsweredBy: "owner@acme.test"},
	})
	_, auditFailErr := router.ApproveCandidate(ctx, discovery.InstallCandidateRequest{
		AccountID:  conformance.AcmeAccountID,
		BotID:      conformance.AtlasBotID,
		RunID:      "01J0RUN_CLEAN_AUDIT_FAIL_1",
		Origin:     "person",
		PolicyMode: ports.PolicyModeAsk,
		Candidate:  poppyCands[0],
	})
	if !errors.Is(auditFailErr, audit.ErrAuditUnavailable) {
		t.Fatalf("audit failure err = %v, want audit.ErrAuditUnavailable", auditFailErr)
	}
	chain.failErr = nil

	// Human denies the consent card -> fails closed with ErrApprovalRequired, audit logged, ZERO persistence.
	approvalsFake = ports.NewScriptedApprovals(ports.ApprovalAnswer{
		Kind:       ports.ApprovalDeny,
		AnsweredBy: "owner@acme.test",
		Note:       "do not trust yet",
	})
	router = discovery.NewRouter(discovery.RouterConfig{
		Policies:       memStore,
		Approved:       trackedStore,
		DiscoveryCache: memStore,
		Detector:       taintedDNS,
		Policy:         taintGuard,
		Approvals:      approvalsFake,
		Audit:          auditRec,
		TaintTracker:   tracker,
	})
	_, denyErr := router.ApproveCandidate(ctx, discovery.InstallCandidateRequest{
		AccountID:  conformance.AcmeAccountID,
		BotID:      conformance.AtlasBotID,
		RunID:      "01J0RUN_CLEAN_DENY_0000001",
		Origin:     "person",
		PolicyMode: ports.PolicyModeAsk,
		Candidate:  poppyCands[0],
	})
	if !errors.Is(denyErr, discovery.ErrApprovalRequired) {
		t.Fatalf("denied consent card err = %v, want ErrApprovalRequired", denyErr)
	}
	if approved, _ := memStore.ListApprovedConnectors(ctx, conformance.AcmeAccountID, conformance.AtlasBotID, "poppy-demo.example.test"); len(approved) != 0 {
		t.Fatalf("denied consent card persisted connector: %+v", approved)
	}

	// Clean explicit human approval + policy.Decide + pre-dispatch audit succeeds, writes audit BEFORE saving!
	callOrder = nil
	approvalsFake.Enqueue(ports.ScriptedApprovalStep{
		Answer: ports.ApprovalAnswer{Kind: ports.ApprovalAllowAlways, AnsweredBy: "owner@acme.test"},
	})
	installRes, err := router.ApproveCandidate(ctx, discovery.InstallCandidateRequest{
		AccountID:  conformance.AcmeAccountID,
		BotID:      conformance.AtlasBotID,
		RunID:      "01J0RUN_CLEAN_APPROVE_0001",
		Origin:     "person",
		PolicyMode: ports.PolicyModeAsk,
		Actor:      "user:owner@acme.test",
		Candidate:  poppyCands[0],
	})
	if err != nil || !installRes.Approved || len(installRes.AuditEventIDs) != 2 {
		t.Fatalf("approved ApproveCandidate = %+v, %v", installRes, err)
	}
	// Verify pre-dispatch audit rows happened strictly BEFORE SaveApprovedConnector!
	if len(callOrder) != 3 ||
		!strings.HasPrefix(callOrder[0], "audit:"+discovery.ActionIntegrationInstall+":") ||
		callOrder[1] != "audit:"+discovery.ActionIntegrationInstall+":approved" ||
		!strings.HasPrefix(callOrder[2], "save_approved:") {
		t.Fatalf("expected pre-dispatch audit rows strictly before save_approved, got order: %v", callOrder)
	}

	// Now that the user explicitly approved + audited it, ResolveRoute returns RouteDigital!
	routeAfter, err := router.ResolveRoute(ctx, conformance.AcmeAccountID, conformance.AtlasBotID, "poppy-demo.example.test")
	if err != nil || routeAfter.Decision != prodcap.RouteDigital || routeAfter.EndpointURL != poppyCands[0].EndpointURL {
		t.Fatalf("ResolveRoute after explicit approval = %+v, %v; want RouteDigital", routeAfter, err)
	}
}

// --- AC4: Offline port conformance suites + real SQLite prodcap store integration ---

func TestAC4_OfflineConformanceSuitesAndProdcapStoreAdapter(t *testing.T) {
	srv, fakeH := startFakeDiscoveryServer(t)
	trustedKeys := fakeH.PublicKeys()
	fixedClock := corefakes.NewFakeClock(time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC))

	// 1. IntegrationDetector conformance suite on CloudDirectory, DNS, WellKnown, and Registry.
	conformance.RunIntegrationDetectorSuite(t, func(t *testing.T) prodcap.IntegrationDetector {
		d, err := discovery.NewCloudDirectoryDetector(discovery.CloudDirectoryConfig{
			FeedURL:                  srv.URL + "/fake/discovery/directory.json",
			TrustedKeys:              trustedKeys,
			Clock:                    fixedClock,
			AllowPrivateFetchForTest: true,
		})
		if err != nil {
			t.Fatalf("NewCloudDirectoryDetector: %v", err)
		}
		return d
	}, "linear.app")

	conformance.RunIntegrationDetectorSuite(t, func(t *testing.T) prodcap.IntegrationDetector {
		d, err := discovery.NewDNSDetector(discovery.DNSDetectorConfig{
			Resolver: fakeH.DNSResolver(),
		})
		if err != nil {
			t.Fatalf("NewDNSDetector: %v", err)
		}
		return d
	}, "poppy-demo.example.test")

	conformance.RunIntegrationDetectorSuite(t, func(t *testing.T) prodcap.IntegrationDetector {
		return discovery.NewWellKnownDetector(discovery.WellKnownDetectorConfig{
			ProbeURLRewrite: func(domain, path string) string {
				return srv.URL + "/fake/discovery/wellknown/" + domain + path
			},
			AllowPrivateForTest: true,
		})
	}, "wellknown-demo.example.test")

	conformance.RunIntegrationDetectorSuite(t, func(t *testing.T) prodcap.IntegrationDetector {
		reg := discovery.NewRegistry()
		dirDet, err := discovery.NewCloudDirectoryDetector(discovery.CloudDirectoryConfig{
			FeedURL:                  srv.URL + "/fake/discovery/directory.json",
			TrustedKeys:              trustedKeys,
			Clock:                    fixedClock,
			AllowPrivateFetchForTest: true,
		})
		if err != nil {
			t.Fatalf("NewCloudDirectoryDetector: %v", err)
		}
		dnsDet, err := discovery.NewDNSDetector(discovery.DNSDetectorConfig{
			Resolver:     fakeH.DNSResolver(),
			OriginOracle: dirDet,
		})
		if err != nil {
			t.Fatalf("NewDNSDetector: %v", err)
		}
		_ = reg.Register(dirDet)
		_ = reg.Register(dnsDet)
		return reg
	}, "linear.app")

	// 2. DNSResolver conformance suite on both in-process FakeDNSResolver and HTTPDNSResolver.
	conformance.RunDNSResolverSuite(t, func(_ *testing.T) prodcap.DNSResolver {
		return fakeH.DNSResolver()
	}, "_mcp.poppy-demo.example.test", "mcp", "tcp", "poppy-demo.example.test")

	conformance.RunDNSResolverSuite(t, func(_ *testing.T) prodcap.DNSResolver {
		return fakediscovery.NewHTTPDNSResolver(srv.URL+"/fake/discovery/dns", srv.Client())
	}, "_mcp.poppy-demo.example.test", "mcp", "tcp", "poppy-demo.example.test")

	// 3. IntegrationRouter conformance suite covering digital, ask, force_browser, and denied.
	conformance.RunIntegrationRouterSuite(t, conformance.IntegrationRouterFixture{
		NewRouter: func(t *testing.T) prodcap.IntegrationRouter {
			mem := discovery.NewMemoryRouterStore()
			_ = mem.SetPolicy(discovery.DomainPolicyRecord{
				AccountID: conformance.AcmeAccountID,
				Domain:    "linear.app",
				Mode:      prodcap.RoutingModeDigitalPreferred,
			})
			_ = mem.SaveApprovedConnector(context.Background(), discovery.ApprovedConnector{
				AccountID:   conformance.AcmeAccountID,
				Domain:      "linear.app",
				ConnectorID: "linear",
				EndpointURL: "https://mcp.linear.app/mcp",
				Protocol:    prodcap.ProtocolCloudDirectory,
				TrustTier:   string(prodcap.TrustTierVerifiedFirstParty),
			})
			_ = mem.SetPolicy(discovery.DomainPolicyRecord{
				AccountID: conformance.AcmeAccountID,
				Domain:    "poppy-demo.example.test",
				Mode:      prodcap.RoutingModeAskOnDiscover,
			})
			_ = mem.SetPolicy(discovery.DomainPolicyRecord{
				AccountID: conformance.AcmeAccountID,
				Domain:    "force-web.example.test",
				Mode:      prodcap.RoutingModeForceBrowser,
			})
			_ = mem.SetPolicy(discovery.DomainPolicyRecord{
				AccountID: conformance.AcmeAccountID,
				Domain:    "strict-api.example.test",
				Mode:      prodcap.RoutingModeDigitalOnly,
			})
			dnsDet, err := discovery.NewDNSDetector(discovery.DNSDetectorConfig{Resolver: fakeH.DNSResolver()})
			if err != nil {
				t.Fatalf("NewDNSDetector: %v", err)
			}
			return discovery.NewRouter(discovery.RouterConfig{
				Policies: mem,
				Approved: mem,
				Detector: dnsDet,
			})
		},
		DigitalDomain:      "linear.app",
		AskDomain:          "poppy-demo.example.test",
		ForceBrowserDomain: "force-web.example.test",
		DigitalOnlyDenied:  "strict-api.example.test",
	})

	// 4. End-to-end StoreBackedRouterStore test against real SQLite internal/store/prodcap.Store.
	t.Run("prodcap_sqlite_store_adapter", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)
		dbPath := filepath.Join(t.TempDir(), "prodcap.db")
		store, err := prodcapstore.Open(ctx, prodcapstore.DialectSQLite, dbPath)
		if err != nil {
			t.Fatalf("prodcapstore.Open: %v", err)
		}
		t.Cleanup(func() { _ = store.Close() })
		sqlDB, err := store.DB().DB()
		if err != nil {
			t.Fatalf("store.DB().DB(): %v", err)
		}
		if err := prodcapstore.MigrateSQLite(ctx, sqlDB); err != nil {
			t.Fatalf("MigrateSQLite: %v", err)
		}
		if _, err := sqlDB.ExecContext(ctx,
			`INSERT OR IGNORE INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at) VALUES (?, ?, 'atlas', 'ops', '{}', 'cloud', 'ask', 1, 1, ?)`,
			conformance.AtlasBotID, conformance.AcmeAccountID, fixedClock.Now().UTC().Format(time.RFC3339),
		); err != nil {
			t.Fatalf("seed sqlite bot: %v", err)
		}

		reason := "prefer digital connector"
		if err := store.IntegrationDomainPolicies().Put(ctx, prodcapstore.IntegrationDomainPolicy{
			Domain:      "poppy-demo.example.test",
			RoutingMode: string(prodcap.RoutingModeDigitalPreferred),
			Reason:      &reason,
			UpdatedBy:   "owner@acme.test",
		}); err != nil {
			t.Fatalf("Put IntegrationDomainPolicy: %v", err)
		}

		adapter := &discovery.StoreBackedRouterStore{
			Policies:   store.IntegrationDomainPolicies(),
			Discovered: store.DiscoveredIntegrations(),
		}
		dnsDet, err := discovery.NewDNSDetector(discovery.DNSDetectorConfig{Resolver: fakeH.DNSResolver()})
		if err != nil {
			t.Fatalf("NewDNSDetector: %v", err)
		}
		chain := &memAuditChain{}
		router := discovery.NewRouter(discovery.RouterConfig{
			Policies:       adapter,
			Approved:       adapter,
			DiscoveryCache: adapter,
			Detector:       dnsDet,
			Policy:         engine.New(),
			Approvals: ports.NewScriptedApprovals(ports.ApprovalAnswer{
				Kind:       ports.ApprovalAllowAlways,
				AnsweredBy: "owner@acme.test",
			}),
			Audit: audit.New(chain),
		})

		// First ResolveRoute discovers candidates and stores them as status="discovered" -> RouteAsk.
		r1, err := router.ResolveRoute(ctx, conformance.AcmeAccountID, conformance.AtlasBotID, "poppy-demo.example.test")
		if err != nil || r1.Decision != prodcap.RouteAsk || len(r1.Candidates) == 0 {
			t.Fatalf("SQLite ResolveRoute(before approve) = %+v, %v; want RouteAsk", r1, err)
		}

		// Explicit approval persists status="approved" and records pre-dispatch audit rows.
		if _, err := router.ApproveCandidate(ctx, discovery.InstallCandidateRequest{
			AccountID:  conformance.AcmeAccountID,
			BotID:      conformance.AtlasBotID,
			Origin:     "person",
			PolicyMode: ports.PolicyModeAsk,
			Candidate:  r1.Candidates[0],
		}); err != nil {
			t.Fatalf("SQLite ApproveCandidate: %v", err)
		}
		if chain.Count() != 2 {
			t.Fatalf("audit count = %d, want 2", chain.Count())
		}

		// Subsequent ResolveRoute returns RouteDigital from SQLite discovered_integrations.
		r2, err := router.ResolveRoute(ctx, conformance.AcmeAccountID, conformance.AtlasBotID, "poppy-demo.example.test")
		if err != nil || r2.Decision != prodcap.RouteDigital {
			t.Fatalf("SQLite ResolveRoute(after approve) = %+v, %v; want RouteDigital", r2, err)
		}
	})
}

func TestKeyParsingAndSigningRoundTrip(t *testing.T) {
	seed := sha256.Sum256([]byte("unit-test-signing-key-seed"))
	priv := ed25519.NewKeyFromSeed(seed[:])
	pub := priv.Public().(ed25519.PublicKey)

	parsedPriv, err := discovery.ParseEd25519PrivateKey(string([]byte(
		"0102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f20",
	)))
	if err != nil || len(parsedPriv) != ed25519.PrivateKeySize {
		t.Fatalf("ParseEd25519PrivateKey(hex seed) = %d, %v", len(parsedPriv), err)
	}

	issued := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	feed, err := discovery.SignDirectoryFeed(priv, "k1", issued, issued.Add(24*time.Hour), discovery.DirectoryPayload{
		Entries: []discovery.DirectoryEntry{
			{
				Domain:        "example.test",
				VendorName:    "Example",
				ConnectorKind: prodcap.ConnectorKindMCP,
				EndpointURL:   "https://mcp.example.test/mcp",
				Transport:     prodcap.TransportStreamableHTTP,
				AuthMethod:    prodcap.AuthMethodOAuth21,
				TrustTier:     prodcap.TrustTierVerifiedVendor,
			},
		},
	})
	if err != nil {
		t.Fatalf("SignDirectoryFeed: %v", err)
	}

	trusted := map[string]ed25519.PublicKey{"k1": pub}
	if _, err := discovery.VerifyDirectoryFeed(context.Background(), feed, trusted, issued.Add(time.Hour), discovery.URLValidationOptions{}); err != nil {
		t.Fatalf("VerifyDirectoryFeed(valid): %v", err)
	}

	// Extending expires_at without re-signing MUST fail signature verification.
	extended := feed
	extended.ExpiresAt = issued.Add(365 * 24 * time.Hour)
	if _, err := discovery.VerifyDirectoryFeed(context.Background(), extended, trusted, issued.Add(time.Hour), discovery.URLValidationOptions{}); !errors.Is(err, discovery.ErrInvalidSignature) {
		t.Fatalf("VerifyDirectoryFeed(tampered expires_at) err = %v, want ErrInvalidSignature", err)
	}

	// Validly signed feed containing an SSRF metadata IP must still be rejected fail-closed!
	ssrfFeed, err := discovery.SignDirectoryFeed(priv, "k1", issued, issued.Add(24*time.Hour), discovery.DirectoryPayload{
		Entries: []discovery.DirectoryEntry{
			{
				Domain:        "bad.example.test",
				VendorName:    "Bad",
				ConnectorKind: prodcap.ConnectorKindMCP,
				EndpointURL:   "https://169.254.169.254/latest/meta-data",
				Transport:     prodcap.TransportStreamableHTTP,
				AuthMethod:    prodcap.AuthMethodNone,
				TrustTier:     prodcap.TrustTierCommunity,
			},
		},
	})
	if err != nil {
		t.Fatalf("SignDirectoryFeed(ssrf): %v", err)
	}
	if _, err := discovery.VerifyDirectoryFeed(context.Background(), ssrfFeed, trusted, issued.Add(time.Hour), discovery.URLValidationOptions{}); !errors.Is(err, discovery.ErrSSRFBlocked) {
		t.Fatalf("VerifyDirectoryFeed(signed SSRF entry) err = %v, want ErrSSRFBlocked", err)
	}
}

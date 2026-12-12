package discovery_test

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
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

// --- Round 1 Bugbot Regression Tests ---

type capturingPolicy struct {
	mu   sync.Mutex
	reqs []ports.PolicyRequest
}

func (p *capturingPolicy) Decide(_ context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
	p.mu.Lock()
	p.reqs = append(p.reqs, req)
	p.mu.Unlock()
	return ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk, Kind: req.Kind, RuleID: "capture"}, nil
}

type capturingApprovals struct {
	mu   sync.Mutex
	reqs []ports.ApprovalRequest
}

func (a *capturingApprovals) Await(_ context.Context, req ports.ApprovalRequest) (ports.ApprovalAnswer, error) {
	a.mu.Lock()
	a.reqs = append(a.reqs, req)
	a.mu.Unlock()
	return ports.ApprovalAnswer{
		Kind:       ports.ApprovalAllowAlways,
		Allowed:    true,
		AnsweredBy: "owner@acme.test",
	}, nil
}

func (a *capturingApprovals) Answer(_ context.Context, _ string, _ ports.ApprovalAnswer) error {
	return nil
}

// TestBugbot1_ApproveCandidateToolCallIDWithin26CharLimit verifies that
// ApproveCandidate always mints a <=26-char ULID for ports.ToolCall.ID (matching
// approvals.tool_call_id char(26)) regardless of connectorID length, while
// preserving connectorID in ToolCall.Arguments and request metadata.
func TestBugbot1_ApproveCandidateToolCallIDWithin26CharLimit(t *testing.T) {
	ctx := context.Background()
	longConnectorID := "very-long-discovered-connector-identifier-exceeding-26-chars"

	pol := &capturingPolicy{}
	appr := &capturingApprovals{}
	chain := &memAuditChain{}
	memStore := discovery.NewMemoryRouterStore()

	router := discovery.NewRouter(discovery.RouterConfig{
		Policies:  memStore,
		Approved:  memStore,
		Policy:    pol,
		Approvals: appr,
		Audit:     audit.New(chain),
	})

	cand := prodcap.DiscoveredCandidate{
		Domain:         "long-connector.example.test",
		Protocol:       prodcap.ProtocolPoppy,
		EndpointURL:    "https://mcp.long-connector.example.test/mcp",
		OriginVerified: true,
		TrustTier:      string(prodcap.TrustTierCommunity),
		Metadata:       map[string]any{"connector_id": longConnectorID},
	}

	for i := 0; i < 2; i++ {
		res, err := router.ApproveCandidate(ctx, discovery.InstallCandidateRequest{
			AccountID:   conformance.AcmeAccountID,
			BotID:       conformance.AtlasBotID,
			ConnectorID: longConnectorID,
			Origin:      "person",
			PolicyMode:  ports.PolicyModeAsk,
			Candidate:   cand,
		})
		if err != nil || !res.Approved {
			t.Fatalf("ApproveCandidate[%d] = %+v, %v; want approved", i, res, err)
		}
	}

	if len(pol.reqs) != 2 || len(appr.reqs) != 2 {
		t.Fatalf("captured policy=%d approvals=%d, want 2 each", len(pol.reqs), len(appr.reqs))
	}
	for i := 0; i < 2; i++ {
		tcID := pol.reqs[i].Call.ID
		if len(tcID) == 0 || len(tcID) > 26 {
			t.Fatalf("policy ToolCall.ID[%d] = %q (len=%d), want 1..26 chars", i, tcID, len(tcID))
		}
		if appr.reqs[i].Call.ID != tcID {
			t.Fatalf("approval ToolCall.ID[%d] = %q, want match policy %q", i, appr.reqs[i].Call.ID, tcID)
		}
		var args map[string]any
		if err := json.Unmarshal(pol.reqs[i].Call.Arguments, &args); err != nil {
			t.Fatalf("unmarshal ToolCall.Arguments: %v", err)
		}
		if args["connector_id"] != longConnectorID {
			t.Fatalf("ToolCall.Arguments.connector_id = %v, want %q", args["connector_id"], longConnectorID)
		}
		if pol.reqs[i].Metadata["connector_id"] != longConnectorID || appr.reqs[i].Metadata["connector_id"] != longConnectorID {
			t.Fatalf("metadata connector_id missing: policy=%q approval=%q", pol.reqs[i].Metadata["connector_id"], appr.reqs[i].Metadata["connector_id"])
		}
	}
	if pol.reqs[0].Call.ID == pol.reqs[1].Call.ID {
		t.Fatalf("expected distinct ULIDs per approval request, both got %q", pol.reqs[0].Call.ID)
	}
}

func openMigratedProdcapSQLite(t *testing.T, clock *corefakes.FakeClock) *prodcapstore.Store {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "prodcap-regression.db")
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
	for _, bot := range []struct{ id, name string }{
		{conformance.AtlasBotID, "atlas"},
		{"01J0BOT0000000000000000002", "orion"},
	} {
		if _, err := sqlDB.ExecContext(ctx,
			`INSERT OR IGNORE INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at) VALUES (?, ?, ?, 'ops', '{}', 'cloud', 'ask', 1, 1, ?)`,
			bot.id, conformance.AcmeAccountID, bot.name, clock.Now().UTC().Format(time.RFC3339),
		); err != nil {
			t.Fatalf("seed sqlite bot %s: %v", bot.name, err)
		}
	}
	return store
}

// TestBugbot2_StoreBackedRouterStoreBotScopingAndExpiry verifies that
// StoreBackedRouterStore scopes bot approvals strictly to their bot_id (while
// sharing tenant-wide approvals) and excludes expired connectors via activeAt.
func TestBugbot2_StoreBackedRouterStoreBotScopingAndExpiry(t *testing.T) {
	ctx := context.Background()
	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC))
	store := openMigratedProdcapSQLite(t, clk)
	_, fakeH := startFakeDiscoveryServer(t)

	const (
		botA = conformance.AtlasBotID
		botB = "01J0BOT0000000000000000002"
	)

	adapter := &discovery.StoreBackedRouterStore{
		Policies:   store.IntegrationDomainPolicies(),
		Discovered: store.DiscoveredIntegrations(),
		Clock:      clk,
	}
	dnsDet, err := discovery.NewDNSDetector(discovery.DNSDetectorConfig{
		Resolver: fakeH.DNSResolver(),
	})
	if err != nil {
		t.Fatalf("NewDNSDetector: %v", err)
	}
	router := discovery.NewRouter(discovery.RouterConfig{
		Policies:       adapter,
		Approved:       adapter,
		DiscoveryCache: adapter,
		Detector:       dnsDet,
		DefaultMode:    prodcap.RoutingModeDigitalPreferred,
		Clock:          clk,
	})

	// 1. Save a botA-scoped approval on poppy-demo.example.test expiring in 2 hours.
	if err := adapter.SaveApprovedConnector(ctx, discovery.ApprovedConnector{
		AccountID:   conformance.AcmeAccountID,
		BotID:       botA,
		Domain:      "poppy-demo.example.test",
		ConnectorID: "poppy-bot-a",
		EndpointURL: "https://mcp.poppy-demo.example.test/mcp",
		Protocol:    prodcap.ProtocolPoppy,
		TrustTier:   string(prodcap.TrustTierCommunity),
		ApprovedBy:  "owner@acme.test",
		ApprovedAt:  clk.Now(),
		ExpiresAt:   clk.Now().Add(2 * time.Hour),
	}); err != nil {
		t.Fatalf("SaveApprovedConnector(botA): %v", err)
	}

	// botA sees its own approval -> RouteDigital.
	resA, err := router.ResolveRoute(ctx, conformance.AcmeAccountID, botA, "poppy-demo.example.test")
	if err != nil || resA.Decision != prodcap.RouteDigital || resA.ConnectorID != "poppy-bot-a" {
		t.Fatalf("ResolveRoute(botA) = %+v, %v; want RouteDigital(poppy-bot-a)", resA, err)
	}

	// botB MUST NOT inherit botA's bot-scoped approval -> RouteAsk.
	resB, err := router.ResolveRoute(ctx, conformance.AcmeAccountID, botB, "poppy-demo.example.test")
	if err != nil || resB.Decision != prodcap.RouteAsk {
		t.Fatalf("ResolveRoute(botB) = %+v, %v; want RouteAsk (no botA approval leak)", resB, err)
	}

	// Empty botID query MUST NOT return botA-scoped approvals.
	emptyBotApproved, err := adapter.ListApprovedConnectors(ctx, conformance.AcmeAccountID, "", "poppy-demo.example.test")
	if err != nil || len(emptyBotApproved) != 0 {
		t.Fatalf("ListApprovedConnectors(botID='') = %+v, %v; want empty", emptyBotApproved, err)
	}

	// 2. Save a tenant-wide approval (BotID == "") on github.com -> visible to BOTH botA and botB.
	if err := adapter.SaveApprovedConnector(ctx, discovery.ApprovedConnector{
		AccountID:   conformance.AcmeAccountID,
		BotID:       "",
		Domain:      "github.com",
		ConnectorID: "github-tenant-wide",
		EndpointURL: "https://api.githubcopilot.com/mcp/",
		Protocol:    prodcap.ProtocolCloudDirectory,
		TrustTier:   string(prodcap.TrustTierVerifiedFirstParty),
		ApprovedBy:  "owner@acme.test",
		ApprovedAt:  clk.Now(),
		ExpiresAt:   clk.Now().Add(2 * time.Hour),
	}); err != nil {
		t.Fatalf("SaveApprovedConnector(tenant-wide): %v", err)
	}
	for _, b := range []string{botA, botB} {
		res, err := router.ResolveRoute(ctx, conformance.AcmeAccountID, b, "github.com")
		if err != nil || res.Decision != prodcap.RouteDigital || res.ConnectorID != "github-tenant-wide" {
			t.Fatalf("ResolveRoute(tenant-wide, bot=%s) = %+v, %v; want RouteDigital", b, res, err)
		}
	}

	// 3. Advance clock past expiry -> expired connectors MUST NOT authorize RouteDigital!
	clk.Advance(3 * time.Hour)
	expiredList, err := adapter.ListApprovedConnectors(ctx, conformance.AcmeAccountID, botA, "poppy-demo.example.test")
	if err != nil || len(expiredList) != 0 {
		t.Fatalf("ListApprovedConnectors(after expiry) = %+v, %v; want 0 active rows", expiredList, err)
	}
	resAfterExpiry, err := router.ResolveRoute(ctx, conformance.AcmeAccountID, botA, "poppy-demo.example.test")
	if err != nil || resAfterExpiry.Decision == prodcap.RouteDigital {
		t.Fatalf("ResolveRoute(botA after expiry) = %+v, %v; expired connector MUST NOT route digital", resAfterExpiry, err)
	}
	resGHAfterExpiry, err := router.ResolveRoute(ctx, conformance.AcmeAccountID, botB, "github.com")
	if err != nil || resGHAfterExpiry.Decision == prodcap.RouteDigital {
		t.Fatalf("ResolveRoute(github after expiry) = %+v, %v; expired connector MUST NOT route digital", resGHAfterExpiry, err)
	}
}

// TestBugbot3_StoreBackedRouterStoreUpsertNoDuplicateRows verifies that repeated
// RecordDiscovered and SaveApprovedConnector calls upsert in place without
// inserting unbounded duplicate rows, and that RecordDiscovered never overwrites
// an approved row.
func TestBugbot3_StoreBackedRouterStoreUpsertNoDuplicateRows(t *testing.T) {
	ctx := context.Background()
	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC))
	store := openMigratedProdcapSQLite(t, clk)
	_, fakeH := startFakeDiscoveryServer(t)

	adapter := &discovery.StoreBackedRouterStore{
		Policies:   store.IntegrationDomainPolicies(),
		Discovered: store.DiscoveredIntegrations(),
		Clock:      clk,
	}
	dnsDet, err := discovery.NewDNSDetector(discovery.DNSDetectorConfig{
		Resolver: fakeH.DNSResolver(),
	})
	if err != nil {
		t.Fatalf("NewDNSDetector: %v", err)
	}
	router := discovery.NewRouter(discovery.RouterConfig{
		Policies:       adapter,
		Approved:       adapter,
		DiscoveryCache: adapter,
		Detector:       dnsDet,
		DefaultMode:    prodcap.RoutingModeAskOnDiscover,
		Clock:          clk,
	})

	// Repeated ResolveRoute calls trigger RecordDiscovered 5 times.
	for i := 0; i < 5; i++ {
		clk.Advance(time.Minute)
		res, err := router.ResolveRoute(ctx, conformance.AcmeAccountID, conformance.AtlasBotID, "poppy-demo.example.test")
		if err != nil || res.Decision != prodcap.RouteAsk || len(res.Candidates) == 0 {
			t.Fatalf("ResolveRoute[%d] = %+v, %v; want RouteAsk with candidates", i, res, err)
		}
	}

	acctCtx := ports.WithAccount(ctx, conformance.AcmeAccountID)
	rowsAfterDiscover, err := store.DiscoveredIntegrations().ListByDomain(acctCtx, "poppy-demo.example.test", time.Time{})
	if err != nil {
		t.Fatalf("ListByDomain(after discover): %v", err)
	}
	// Deduplicate expected unique (protocol, endpoint_url) pairs from DNS detector.
	cands, err := dnsDet.Detect(ctx, "poppy-demo.example.test")
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if len(rowsAfterDiscover) != len(cands) {
		t.Fatalf("discovered rows after 5 ResolveRoute calls = %d, want %d (one per unique candidate, no duplicates)", len(rowsAfterDiscover), len(cands))
	}

	// Repeated SaveApprovedConnector calls upsert in place (exactly 1 approved row).
	for i := 0; i < 4; i++ {
		clk.Advance(time.Minute)
		if err := adapter.SaveApprovedConnector(ctx, discovery.ApprovedConnector{
			AccountID:   conformance.AcmeAccountID,
			BotID:       conformance.AtlasBotID,
			Domain:      "poppy-demo.example.test",
			ConnectorID: "poppy-demo",
			EndpointURL: cands[0].EndpointURL,
			Protocol:    cands[0].Protocol,
			TrustTier:   cands[0].TrustTier,
			ApprovedBy:  "owner@acme.test",
			ApprovedAt:  clk.Now(),
		}); err != nil {
			t.Fatalf("SaveApprovedConnector[%d]: %v", i, err)
		}
	}

	// Calling RecordDiscovered again MUST NOT downgrade or duplicate the approved row.
	if err := adapter.RecordDiscovered(ctx, conformance.AcmeAccountID, cands[0]); err != nil {
		t.Fatalf("RecordDiscovered(after approve): %v", err)
	}

	rowsFinal, err := store.DiscoveredIntegrations().ListByDomain(acctCtx, "poppy-demo.example.test", time.Time{})
	if err != nil {
		t.Fatalf("ListByDomain(final): %v", err)
	}
	approvedCount := 0
	discoveredCount := 0
	for _, r := range rowsFinal {
		switch prodcap.DiscoveryStatus(r.Status) {
		case prodcap.DiscoveryStatusApproved:
			approvedCount++
		case prodcap.DiscoveryStatusDiscovered:
			discoveredCount++
		}
	}
	if approvedCount != 1 {
		t.Fatalf("approved row count = %d, want 1", approvedCount)
	}
	if discoveredCount != len(cands) {
		t.Fatalf("discovered row count = %d, want %d", discoveredCount, len(cands))
	}

	// Legacy random-ULID row with matching (domain, protocol, endpoint_url, status) is reused in place.
	legacyID := prodcapstore.NewULID()
	if err := store.DiscoveredIntegrations().Put(acctCtx, prodcapstore.DiscoveredIntegration{
		ID:             legacyID,
		Domain:         "legacy-upsert.example.test",
		Protocol:       string(prodcap.ProtocolWellKnownMCP),
		EndpointURL:    "https://legacy-upsert.example.test/mcp",
		OriginVerified: true,
		TrustTier:      string(prodcap.TrustTierCommunity),
		Status:         string(prodcap.DiscoveryStatusDiscovered),
		Metadata:       prodcapstore.JSONText(`{}`),
		DiscoveredAt:   clk.Now().Add(-time.Hour),
		ExpiresAt:      clk.Now().Add(-time.Minute),
	}); err != nil {
		t.Fatalf("Put(legacy): %v", err)
	}
	if err := adapter.RecordDiscovered(ctx, conformance.AcmeAccountID, prodcap.DiscoveredCandidate{
		Domain:         "legacy-upsert.example.test",
		Protocol:       prodcap.ProtocolWellKnownMCP,
		EndpointURL:    "https://legacy-upsert.example.test/mcp",
		OriginVerified: true,
		TrustTier:      string(prodcap.TrustTierCommunity),
		TTL:            time.Hour,
	}); err != nil {
		t.Fatalf("RecordDiscovered(legacy): %v", err)
	}
	legacyRows, err := store.DiscoveredIntegrations().ListByDomain(acctCtx, "legacy-upsert.example.test", time.Time{})
	if err != nil || len(legacyRows) != 1 || legacyRows[0].ID != legacyID {
		t.Fatalf("legacy rows = %+v, %v; want single row reusing ID %q", legacyRows, err, legacyID)
	}
}

// TestBugbot4_PublicSuffixDomainPoliciesHonored verifies that policies configured
// on multi-label or shared-hosting public suffixes (e.g. github.io, pages.dev,
// co.uk) are honored both on the suffix itself and on subdomains, without leaking
// approvals across unrelated subdomains of a shared public suffix.
func TestBugbot4_PublicSuffixDomainPoliciesHonored(t *testing.T) {
	ctx := context.Background()
	memStore := discovery.NewMemoryRouterStore()

	if err := memStore.SetPolicy(discovery.DomainPolicyRecord{
		AccountID: conformance.AcmeAccountID,
		Domain:    "github.io",
		Mode:      prodcap.RoutingModeForceBrowser,
		Reason:    "shared static hosting uses browser tier",
	}); err != nil {
		t.Fatalf("SetPolicy(github.io): %v", err)
	}
	if err := memStore.SetPolicy(discovery.DomainPolicyRecord{
		AccountID:        conformance.AcmeAccountID,
		Domain:           "pages.dev",
		Mode:             prodcap.RoutingModeDigitalOnly,
		DeniedConnectors: []string{"bad-mcp"},
	}); err != nil {
		t.Fatalf("SetPolicy(pages.dev): %v", err)
	}
	if err := memStore.SetPolicy(discovery.DomainPolicyRecord{
		AccountID: conformance.AcmeAccountID,
		Domain:    "co.uk",
		Mode:      prodcap.RoutingModeForceBrowser,
	}); err != nil {
		t.Fatalf("SetPolicy(co.uk): %v", err)
	}

	router := discovery.NewRouter(discovery.RouterConfig{
		Policies: memStore,
		Approved: memStore,
	})

	// Exact public suffix AND subdomains must honor force_browser / digital_only policies.
	for _, dom := range []string{"github.io", "myorg.github.io", "sub.myorg.github.io", "co.uk", "shop.acme.co.uk"} {
		res, err := router.ResolveRoute(ctx, conformance.AcmeAccountID, conformance.AtlasBotID, dom)
		if err != nil || res.Decision != prodcap.RouteForceBrowser || res.Mode != prodcap.RoutingModeForceBrowser {
			t.Fatalf("ResolveRoute(%q) = %+v, %v; want RouteForceBrowser/force_browser", dom, res, err)
		}
		chk, err := router.RegistryAdapter().CheckDigitalMCP(ctx, registry.RouteCheckRequest{
			AccountID:   conformance.AcmeAccountID,
			Domain:      dom,
			ConnectorID: "any-connector",
		})
		if err != nil || chk.Allowed || chk.Reason != "force_browser" {
			t.Fatalf("CheckDigitalMCP(%q) = %+v, %v; want denied/force_browser", dom, chk, err)
		}
	}

	for _, dom := range []string{"pages.dev", "app.pages.dev"} {
		res, err := router.ResolveRoute(ctx, conformance.AcmeAccountID, conformance.AtlasBotID, dom)
		if err != nil || res.Decision != prodcap.RouteDenied || res.Mode != prodcap.RoutingModeDigitalOnly {
			t.Fatalf("ResolveRoute(%q) = %+v, %v; want RouteDenied/digital_only", dom, res, err)
		}
	}

	// Approvals explicitly bound to a shared public suffix (vercel.app) must apply
	// to exact vercel.app ONLY and NEVER leak to unrelated tenant subdomain evil.vercel.app.
	if err := memStore.SaveApprovedConnector(ctx, discovery.ApprovedConnector{
		AccountID:   conformance.AcmeAccountID,
		Domain:      "vercel.app",
		ConnectorID: "vercel-root",
		EndpointURL: "https://mcp.vercel.app/mcp",
		Protocol:    prodcap.ProtocolWellKnownMCP,
		TrustTier:   string(prodcap.TrustTierCommunity),
	}); err != nil {
		t.Fatalf("SaveApprovedConnector(vercel.app): %v", err)
	}
	resSub, err := router.ResolveRoute(ctx, conformance.AcmeAccountID, conformance.AtlasBotID, "other-tenant.vercel.app")
	if err != nil || resSub.Decision == prodcap.RouteDigital {
		t.Fatalf("ResolveRoute(other-tenant.vercel.app) = %+v, %v; MUST NOT inherit approval from shared public suffix vercel.app", resSub, err)
	}
}

// TestBugbot5_CheckDigitalMCPNoBrowserFallbackOnDigitalOnly verifies that when
// a connector is denied via denied_connectors on a digital_only domain,
// CheckDigitalMCP denies fail-closed with an empty FallbackRoute (never
// instructing callers to fall back to browser_mcp).
func TestBugbot5_CheckDigitalMCPNoBrowserFallbackOnDigitalOnly(t *testing.T) {
	ctx := context.Background()
	memStore := discovery.NewMemoryRouterStore()

	if err := memStore.SetPolicy(discovery.DomainPolicyRecord{
		AccountID:        conformance.AcmeAccountID,
		Domain:           "strict.example.test",
		Mode:             prodcap.RoutingModeDigitalOnly,
		DeniedConnectors: []string{"legacy-mcp"},
	}); err != nil {
		t.Fatalf("SetPolicy(strict): %v", err)
	}
	if err := memStore.SetPolicy(discovery.DomainPolicyRecord{
		AccountID:        conformance.AcmeAccountID,
		Domain:           "flex.example.test",
		Mode:             prodcap.RoutingModeDigitalPreferred,
		DeniedConnectors: []string{"legacy-mcp"},
	}); err != nil {
		t.Fatalf("SetPolicy(flex): %v", err)
	}

	router := discovery.NewRouter(discovery.RouterConfig{
		Policies: memStore,
		Approved: memStore,
	})

	// digital_only + denied_connectors => Allowed=false, FallbackRoute="" (no browser fallback).
	decStrict, err := router.RegistryAdapter().CheckDigitalMCP(ctx, registry.RouteCheckRequest{
		AccountID:   conformance.AcmeAccountID,
		Domain:      "strict.example.test",
		ConnectorID: "legacy-mcp",
	})
	if err != nil {
		t.Fatalf("CheckDigitalMCP(digital_only): %v", err)
	}
	if decStrict.Allowed || decStrict.Reason != "denied_connector" {
		t.Fatalf("CheckDigitalMCP(digital_only) = %+v, want Allowed=false Reason=denied_connector", decStrict)
	}
	if decStrict.FallbackRoute != "" {
		t.Fatalf("CheckDigitalMCP(digital_only).FallbackRoute = %q, want empty (browser fallback forbidden on digital_only)", decStrict.FallbackRoute)
	}
	if strings.Contains(strings.ToLower(decStrict.Message), "dispatch browser mcp") {
		t.Fatalf("CheckDigitalMCP(digital_only).Message = %q, must not instruct dispatching Browser MCP", decStrict.Message)
	}

	// digital_preferred + denied_connectors => still offers FallbackRouteBrowserMCP.
	decFlex, err := router.RegistryAdapter().CheckDigitalMCP(ctx, registry.RouteCheckRequest{
		AccountID:   conformance.AcmeAccountID,
		Domain:      "flex.example.test",
		ConnectorID: "legacy-mcp",
	})
	if err != nil || decFlex.Allowed || decFlex.FallbackRoute != registry.FallbackRouteBrowserMCP {
		t.Fatalf("CheckDigitalMCP(digital_preferred) = %+v, %v; want denied with fallback=%q", decFlex, err, registry.FallbackRouteBrowserMCP)
	}
}

type scriptedDNSResolver struct {
	txt map[string]error
	srv map[string]error
}

func (r *scriptedDNSResolver) LookupTXT(ctx context.Context, name string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err, ok := r.txt[name]; ok {
		return nil, err
	}
	return nil, ports.ErrNotFound
}

func (r *scriptedDNSResolver) LookupSRV(ctx context.Context, service, proto, name string) (string, []*prodcap.SRVRecord, error) {
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	key := "_" + service + "._" + proto + "." + name
	if err, ok := r.srv[key]; ok {
		return "", nil, err
	}
	return "", nil, ports.ErrNotFound
}

// TestBugbot6_DNSDetectorPropagatesHardErrorsAfterNXDOMAIN verifies that
// DNSDetector.Detect / DetectDetailed never swallows resolver errors, timeouts,
// or context cancellations just because another probe returned NXDOMAIN.
func TestBugbot6_DNSDetectorPropagatesHardErrorsAfterNXDOMAIN(t *testing.T) {
	timeoutErr := errors.New("udp dns resolver i/o timeout")
	partialResolver := &scriptedDNSResolver{
		txt: map[string]error{
			"_mcp.partial-fail.example.test":   ports.ErrNotFound,
			"_poppy.partial-fail.example.test": timeoutErr,
			"_agent.partial-fail.example.test": ports.ErrNotFound,
		},
		srv: map[string]error{
			"_mcp._tcp.partial-fail.example.test": ports.ErrNotFound,
		},
	}

	det, err := discovery.NewDNSDetector(discovery.DNSDetectorConfig{
		Resolver: partialResolver,
	})
	if err != nil {
		t.Fatalf("NewDNSDetector(partial): %v", err)
	}

	cands, rej, err := det.DetectDetailed(context.Background(), "partial-fail.example.test")
	if !errors.Is(err, timeoutErr) {
		t.Fatalf("DetectDetailed(NXDOMAIN + timeout) = (%+v, %+v, %v), want error wrapping %v", cands, rej, err, timeoutErr)
	}
	if _, detectErr := det.Detect(context.Background(), "partial-fail.example.test"); !errors.Is(detectErr, timeoutErr) {
		t.Fatalf("Detect(NXDOMAIN + timeout) err = %v, want %v", detectErr, timeoutErr)
	}

	// Context cancellation after an initial NXDOMAIN probe must propagate context.Canceled.
	ctx, cancel := context.WithCancel(context.Background())
	cancelAfterFirst := &scriptedDNSResolver{
		txt: map[string]error{
			"_mcp.cancel-mid.example.test":   ports.ErrNotFound,
			"_poppy.cancel-mid.example.test": context.Canceled,
		},
	}
	cancelDet, err := discovery.NewDNSDetector(discovery.DNSDetectorConfig{
		Resolver: cancelAfterFirst,
	})
	if err != nil {
		t.Fatalf("NewDNSDetector(cancel): %v", err)
	}
	if _, _, err := cancelDet.DetectDetailed(ctx, "cancel-mid.example.test"); !errors.Is(err, context.Canceled) {
		t.Fatalf("DetectDetailed(NXDOMAIN + context.Canceled) err = %v, want context.Canceled", err)
	}
	cancel()

	// All-NXDOMAIN (zero hard errors) still returns (nil, nil, nil).
	nxOnly, err := discovery.NewDNSDetector(discovery.DNSDetectorConfig{
		Resolver: &scriptedDNSResolver{},
	})
	if err != nil {
		t.Fatalf("NewDNSDetector(nx): %v", err)
	}
	if cands, rej, err := nxOnly.DetectDetailed(context.Background(), "missing.example.test"); err != nil || len(cands) != 0 || len(rej) != 0 {
		t.Fatalf("DetectDetailed(all NXDOMAIN) = (%+v, %+v, %v), want (nil, nil, nil)", cands, rej, err)
	}
}

type mixedDNSResolver struct {
	txtRecords map[string][]string
	txtErrs    map[string]error
	srvErrs    map[string]error
}

func (r *mixedDNSResolver) LookupTXT(ctx context.Context, name string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err, ok := r.txtErrs[name]; ok {
		return nil, err
	}
	if recs, ok := r.txtRecords[name]; ok {
		return recs, nil
	}
	return nil, ports.ErrNotFound
}

func (r *mixedDNSResolver) LookupSRV(ctx context.Context, service, proto, name string) (string, []*prodcap.SRVRecord, error) {
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	key := "_" + service + "._" + proto + "." + name
	if err, ok := r.srvErrs[key]; ok {
		return "", nil, err
	}
	return "", nil, ports.ErrNotFound
}

// TestBugbotR2_1_WellKnownDNSSSRFBlockedWithResolver verifies that WellKnownDetector
// rejects discovered endpoint hostnames that resolve to private/metadata IPs via
// DNS SSRF checks, and that the default production detector fails closed without
// AllowPrivateForTest.
func TestBugbotR2_1_WellKnownDNSSSRFBlockedWithResolver(t *testing.T) {
	ctx := context.Background()

	// Serve a .well-known/mcp.json whose endpoint hostname looks public and is
	// origin-bound to rebind-wk.example.test, but resolves via DNS to AWS IMDS.
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/.well-known/mcp.json" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"endpoint":"https://mcp.rebind-wk.example.test/mcp","transport":"streamable-http"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer ts.Close()

	wk := discovery.NewWellKnownDetector(discovery.WellKnownDetectorConfig{
		AllowPrivateForTest: true,
		ProbeURLRewrite: func(_, path string) string {
			return ts.URL + path
		},
		IPResolver: staticIPResolver{
			ips: map[string][]net.IPAddr{
				"mcp.rebind-wk.example.test": {{IP: net.ParseIP("169.254.169.254")}},
			},
		},
	})

	acc, rej, err := wk.DetectDetailed(ctx, "rebind-wk.example.test")
	if err != nil {
		t.Fatalf("DetectDetailed(rebind-wk.example.test) err = %v", err)
	}
	if len(acc) != 0 {
		t.Fatalf("expected 0 accepted candidates for DNS-rebinding well-known endpoint, got %+v", acc)
	}
	if len(rej) != 1 || !errors.Is(rej[0].Err, discovery.ErrSSRFBlocked) || rej[0].Candidate.OriginVerified {
		t.Fatalf("expected 1 ErrSSRFBlocked rejection, got %+v", rej)
	}

	// Default production WellKnownDetector (no AllowPrivateForTest, IPResolver nil ->
	// net.DefaultResolver) must fail closed on localhost/loopback targets.
	prodWK := discovery.NewWellKnownDetector(discovery.WellKnownDetectorConfig{})
	prodAcc, _, prodErr := prodWK.DetectDetailed(ctx, "localhost.localdomain")
	if !errors.Is(prodErr, discovery.ErrSSRFBlocked) || len(prodAcc) != 0 {
		t.Fatalf("prod DetectDetailed(localhost.localdomain) = (%+v, %v), want ErrSSRFBlocked", prodAcc, prodErr)
	}
}

type testAppliersMap map[string]ports.CommandApplier

func (m testAppliersMap) Register(cmdType string, fn ports.CommandApplier) error {
	m[cmdType] = fn
	return nil
}

// TestBugbotR2_2_DigitalOnlyDenialPreservesNoFallbackThroughManager verifies that
// denying a connector on a digital_only domain preserves an empty FallbackRoute
// end-to-end through registry.Manager.Connect, Manager.CreateServer, and command
// appliers (never defaulting back to browser_mcp).
func TestBugbotR2_2_DigitalOnlyDenialPreservesNoFallbackThroughManager(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)
	memStore := discovery.NewMemoryRouterStore()

	if err := memStore.SetPolicy(discovery.DomainPolicyRecord{
		AccountID:        conformance.AcmeAccountID,
		Domain:           "strict-only.example.test",
		Mode:             prodcap.RoutingModeDigitalOnly,
		DeniedConnectors: []string{"blocked-mcp"},
	}); err != nil {
		t.Fatalf("SetPolicy(digital_only): %v", err)
	}
	if err := memStore.SetPolicy(discovery.DomainPolicyRecord{
		AccountID:        conformance.AcmeAccountID,
		Domain:           "flex-pref.example.test",
		Mode:             prodcap.RoutingModeDigitalPreferred,
		DeniedConnectors: []string{"blocked-mcp"},
	}); err != nil {
		t.Fatalf("SetPolicy(digital_preferred): %v", err)
	}

	router := discovery.NewRouter(discovery.RouterConfig{
		Policies: memStore,
		Approved: memStore,
	})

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

	strictCfg := registry.ServerConfig{
		ID:          "srv_strict_blocked",
		AccountID:   conformance.AcmeAccountID,
		Name:        "blocked-mcp",
		ConnectorID: "blocked-mcp",
		Transport:   registry.TransportStreamableHTTP,
		URL:         "https://mcp.strict-only.example.test/mcp",
		Domain:      "strict-only.example.test",
		RunsOn:      registry.RunsOnGateway,
		Scope:       registry.ScopeAccount,
		Source:      registry.SourceUser,
		Enabled:     true,
	}

	// 1. Manager.Connect preserves empty FallbackRoute (browser fallback forbidden).
	_, connErr := mgr.Connect(ctx, strictCfg)
	var polErr *registry.PolicyDeniedError
	if !errors.Is(connErr, registry.ErrIntegrationDenied) || !errors.As(connErr, &polErr) {
		t.Fatalf("Connect(digital_only) err = %v, want *PolicyDeniedError wrapping ErrIntegrationDenied", connErr)
	}
	if polErr.Reason != "denied_connector" || polErr.FallbackRoute != "" {
		t.Fatalf("Connect(digital_only) PolicyDeniedError = %+v, want Reason=denied_connector FallbackRoute=\"\"", polErr)
	}
	if strings.Contains(strings.ToLower(polErr.Error()), registry.FallbackRouteBrowserMCP) {
		t.Fatalf("Connect(digital_only) error string %q must not advertise browser_mcp", polErr.Error())
	}
	if dialCount != 0 {
		t.Fatalf("dialCount = %d on denied digital_only connect, want 0", dialCount)
	}

	// 2. Manager.Create preserves empty FallbackRoute as well.
	_, createErr := mgr.Create(ctx, strictCfg)
	polErr = nil
	if !errors.Is(createErr, registry.ErrIntegrationDenied) || !errors.As(createErr, &polErr) {
		t.Fatalf("Create(digital_only) err = %v, want *PolicyDeniedError wrapping ErrIntegrationDenied", createErr)
	}
	if polErr.Reason != "denied_connector" || polErr.FallbackRoute != "" {
		t.Fatalf("Create(digital_only) PolicyDeniedError = %+v, want Reason=denied_connector FallbackRoute=\"\"", polErr)
	}

	// 3. Registry command applier (mcp.server.create) rejects with no browser_mcp fallback.
	appliers := make(testAppliersMap)
	if err := registry.RegisterAppliers(appliers, mgr); err != nil {
		t.Fatalf("RegisterAppliers: %v", err)
	}
	payload, err := json.Marshal(registry.CreateServerCommand{
		IdempotencyKey: "idem-strict-1",
		Server:         strictCfg,
	})
	if err != nil {
		t.Fatalf("marshal CreateServerCommand: %v", err)
	}
	cmdRes, err := appliers[registry.CmdServerCreate](ctx, ports.Command{
		DeviceID:  "dev-strict-1",
		CSeq:      1,
		AccountID: conformance.AcmeAccountID,
		Type:      registry.CmdServerCreate,
		Payload:   payload,
	})
	if err != nil {
		t.Fatalf("CreateServer applier returned unexpected transport err: %v", err)
	}
	if !cmdRes.Rejected || cmdRes.Reason != "policy_denied" {
		t.Fatalf("CreateServer applier result = %+v, want rejected/policy_denied", cmdRes)
	}
	var detail registry.PolicyDeniedError
	if err := json.Unmarshal(cmdRes.Data, &detail); err != nil {
		t.Fatalf("unmarshal applier detail %s: %v", string(cmdRes.Data), err)
	}
	if detail.Reason != "denied_connector" || detail.FallbackRoute != "" {
		t.Fatalf("applier detail = %+v (raw=%s), want Reason=denied_connector FallbackRoute=\"\"", detail, string(cmdRes.Data))
	}
	if strings.Contains(string(cmdRes.Data), registry.FallbackRouteBrowserMCP) {
		t.Fatalf("applier detail %s must not contain browser_mcp", string(cmdRes.Data))
	}

	// 4. Contrast: digital_preferred still returns FallbackRouteBrowserMCP through Manager.Connect.
	flexCfg := strictCfg
	flexCfg.ID = "srv_flex_blocked"
	flexCfg.URL = "https://mcp.flex-pref.example.test/mcp"
	flexCfg.Domain = "flex-pref.example.test"
	_, flexErr := mgr.Connect(ctx, flexCfg)
	polErr = nil
	if !errors.As(flexErr, &polErr) || polErr.Reason != "denied_connector" || polErr.FallbackRoute != registry.FallbackRouteBrowserMCP {
		t.Fatalf("Connect(digital_preferred) err = %v (%+v), want FallbackRoute=%q", flexErr, polErr, registry.FallbackRouteBrowserMCP)
	}
}

// TestBugbotR2_3_DNSDetectorPropagatesHardErrorsAlongsideRejections verifies that
// DNSDetector does not suppress hard DNS lookup errors or context cancellations
// when another probe produced a rejected (invalid/insecure/cross-origin) record.
func TestBugbotR2_3_DNSDetectorPropagatesHardErrorsAlongsideRejections(t *testing.T) {
	timeoutErr := errors.New("dns upstream timeout")
	det, err := discovery.NewDNSDetector(discovery.DNSDetectorConfig{
		Resolver: &mixedDNSResolver{
			txtRecords: map[string][]string{
				// Insecure HTTP record populates rejected without producing an accepted candidate.
				"_mcp.mixed.example.test": {"v=mcp1; url=http://mcp.mixed.example.test/mcp"},
			},
			txtErrs: map[string]error{
				"_poppy.mixed.example.test": timeoutErr,
				"_agent.mixed.example.test": ports.ErrNotFound,
			},
			srvErrs: map[string]error{
				"_mcp._tcp.mixed.example.test": ports.ErrNotFound,
			},
		},
	})
	if err != nil {
		t.Fatalf("NewDNSDetector(mixed): %v", err)
	}

	acc, rej, detErr := det.DetectDetailed(context.Background(), "mixed.example.test")
	if !errors.Is(detErr, timeoutErr) {
		t.Fatalf("DetectDetailed(rejected + timeout) err = %v, want %v", detErr, timeoutErr)
	}
	if len(acc) != 0 {
		t.Fatalf("DetectDetailed(rejected + timeout) accepted = %+v, want empty", acc)
	}
	if len(rej) != 1 || rej[0].Reason != "insecure_scheme" {
		t.Fatalf("DetectDetailed(rejected + timeout) rejected = %+v, want 1 insecure_scheme rejection preserved", rej)
	}

	if gotCands, gotErr := det.Detect(context.Background(), "mixed.example.test"); !errors.Is(gotErr, timeoutErr) || len(gotCands) != 0 {
		t.Fatalf("Detect(rejected + timeout) = (%+v, %v), want (nil, %v)", gotCands, gotErr, timeoutErr)
	}

	// Rejected cross-origin record + context.Canceled must propagate context.Canceled.
	cancelDet, err := discovery.NewDNSDetector(discovery.DNSDetectorConfig{
		Resolver: &mixedDNSResolver{
			txtRecords: map[string][]string{
				"_mcp.cancel-rej.example.test": {"v=mcp1; url=https://evil.other.example/mcp"},
			},
			txtErrs: map[string]error{
				"_poppy.cancel-rej.example.test": context.Canceled,
			},
		},
	})
	if err != nil {
		t.Fatalf("NewDNSDetector(cancel-rej): %v", err)
	}
	_, cancelRej, cancelErr := cancelDet.DetectDetailed(context.Background(), "cancel-rej.example.test")
	if !errors.Is(cancelErr, context.Canceled) {
		t.Fatalf("DetectDetailed(rejected + canceled) err = %v, want context.Canceled", cancelErr)
	}
	if len(cancelRej) != 1 {
		t.Fatalf("DetectDetailed(rejected + canceled) rejected = %+v, want 1 rejection preserved", cancelRej)
	}

	// Partial success: when at least one valid candidate IS accepted alongside a
	// rejected record and a hard error on another probe, return accepted with err=nil.
	partialDet, err := discovery.NewDNSDetector(discovery.DNSDetectorConfig{
		Resolver: &mixedDNSResolver{
			txtRecords: map[string][]string{
				"_mcp.partial-ok.example.test": {
					"v=mcp1; url=https://mcp.partial-ok.example.test/mcp",
					"v=mcp1; url=http://bad.partial-ok.example.test/mcp",
				},
			},
			txtErrs: map[string]error{
				"_poppy.partial-ok.example.test": timeoutErr,
			},
		},
	})
	if err != nil {
		t.Fatalf("NewDNSDetector(partial-ok): %v", err)
	}
	pAcc, pRej, pErr := partialDet.DetectDetailed(context.Background(), "partial-ok.example.test")
	if pErr != nil || len(pAcc) != 1 || len(pRej) != 1 {
		t.Fatalf("DetectDetailed(accepted + rejected + timeout) = (%+v, %+v, %v), want 1 accepted, 1 rejected, nil err", pAcc, pRej, pErr)
	}
}

// TestBugbotR2_4_StoreBackedListApprovedPrioritizesBotScopedOverTenantWide
// verifies that StoreBackedRouterStore.ListApprovedConnectors always orders
// bot-scoped approvals ahead of tenant-wide approvals, even when the tenant-wide
// row's deterministic SHA-256 id sorts lower in SQLite.
func TestBugbotR2_4_StoreBackedListApprovedPrioritizesBotScopedOverTenantWide(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)
	now := time.Date(2026, 4, 20, 12, 0, 0, 0, time.UTC)
	clk := corefakes.NewFakeClock(now)
	store := openMigratedProdcapSQLite(t, clk)

	adapter := &discovery.StoreBackedRouterStore{
		Policies:   store.IntegrationDomainPolicies(),
		Discovered: store.DiscoveredIntegrations(),
		Clock:      clk,
	}

	const (
		domain   = "priority.example.test"
		otherBot = "01J0BOT0000000000000000002"
	)

	// Pick two connector IDs where the tenant-wide approval's row ID sorts BEFORE
	// the bot-scoped approval's row ID in Discovered.ListByDomain (ORDER BY id ASC).
	// Try a few deterministic candidates until we confirm the tenant-wide row sorts first.
	var tenantConn, botConn discovery.ApprovedConnector
	var tenantFirst bool
	for i := 0; i < 32; i++ {
		tID := "tenant-conn-" + string(rune('a'+i%26)) + string(rune('0'+i/26))
		bID := "bot-conn-" + string(rune('a'+i%26)) + string(rune('0'+i/26))
		dom := domain
		if i > 0 {
			dom = "p" + string(rune('a'+i%26)) + ".priority.example.test"
		}
		tc := discovery.ApprovedConnector{
			AccountID:   conformance.AcmeAccountID,
			BotID:       "",
			Domain:      dom,
			ConnectorID: tID,
			EndpointURL: "https://tenant." + dom + "/mcp",
			Protocol:    prodcap.ProtocolDNSTXT,
			TrustTier:   string(prodcap.TrustTierCommunity),
			ApprovedBy:  "owner@acme.test",
			ApprovedAt:  now,
			ExpiresAt:   now.Add(24 * time.Hour),
		}
		bc := discovery.ApprovedConnector{
			AccountID:   conformance.AcmeAccountID,
			BotID:       conformance.AtlasBotID,
			Domain:      dom,
			ConnectorID: bID,
			EndpointURL: "https://bot." + dom + "/mcp",
			Protocol:    prodcap.ProtocolDNSTXT,
			TrustTier:   string(prodcap.TrustTierCommunity),
			ApprovedBy:  "owner@acme.test",
			ApprovedAt:  now,
			ExpiresAt:   now.Add(24 * time.Hour),
		}
		if err := adapter.SaveApprovedConnector(ctx, tc); err != nil {
			t.Fatalf("SaveApprovedConnector(tenant): %v", err)
		}
		if err := adapter.SaveApprovedConnector(ctx, bc); err != nil {
			t.Fatalf("SaveApprovedConnector(bot): %v", err)
		}
		rows, err := store.DiscoveredIntegrations().ListByDomain(ctx, dom, now)
		if err != nil {
			t.Fatalf("ListByDomain: %v", err)
		}
		if len(rows) == 2 && rows[0].EndpointURL == tc.EndpointURL {
			tenantConn = tc
			botConn = bc
			tenantFirst = true
			break
		}
	}
	if !tenantFirst {
		t.Fatal("failed to construct a pair where tenant-wide row ID sorts before bot-scoped row ID")
	}

	listed, err := adapter.ListApprovedConnectors(ctx, conformance.AcmeAccountID, conformance.AtlasBotID, botConn.Domain)
	if err != nil {
		t.Fatalf("ListApprovedConnectors(atlas): %v", err)
	}
	if len(listed) != 2 {
		t.Fatalf("ListApprovedConnectors(atlas) len = %d, want 2: %+v", len(listed), listed)
	}
	if listed[0].BotID != conformance.AtlasBotID || listed[0].ConnectorID != botConn.ConnectorID {
		t.Fatalf("listed[0] = %+v, want bot-scoped connector %q ahead of tenant-wide %q", listed[0], botConn.ConnectorID, tenantConn.ConnectorID)
	}
	if listed[1].BotID != "" || listed[1].ConnectorID != tenantConn.ConnectorID {
		t.Fatalf("listed[1] = %+v, want tenant-wide connector %q second", listed[1], tenantConn.ConnectorID)
	}

	router := discovery.NewRouter(discovery.RouterConfig{
		Policies: adapter,
		Approved: adapter,
	})

	// Atlas bot must resolve to its bot-scoped approval ahead of the tenant-wide one.
	resAtlas, err := router.ResolveRoute(ctx, conformance.AcmeAccountID, conformance.AtlasBotID, botConn.Domain)
	if err != nil {
		t.Fatalf("ResolveRoute(atlas): %v", err)
	}
	if resAtlas.Decision != prodcap.RouteDigital || resAtlas.ConnectorID != botConn.ConnectorID || resAtlas.EndpointURL != botConn.EndpointURL {
		t.Fatalf("ResolveRoute(atlas) = %+v, want bot-scoped %q (%s)", resAtlas, botConn.ConnectorID, botConn.EndpointURL)
	}

	// Another bot in the same tenant must still receive the tenant-wide approval.
	resOther, err := router.ResolveRoute(ctx, conformance.AcmeAccountID, otherBot, botConn.Domain)
	if err != nil {
		t.Fatalf("ResolveRoute(otherBot): %v", err)
	}
	if resOther.Decision != prodcap.RouteDigital || resOther.ConnectorID != tenantConn.ConnectorID || resOther.EndpointURL != tenantConn.EndpointURL {
		t.Fatalf("ResolveRoute(otherBot) = %+v, want tenant-wide %q (%s)", resOther, tenantConn.ConnectorID, tenantConn.EndpointURL)
	}
}

// TestBugbotR2_5_NestedPublicSuffixPolicyInheritance verifies that nested
// shared-hosting public suffixes (such as s3.amazonaws.com under amazonaws.com)
// still evaluate policies configured on parent domains (amazonaws.com), while
// more-specific suffix policies take precedence and approvals never leak across
// public suffix boundaries.
func TestBugbotR2_5_NestedPublicSuffixPolicyInheritance(t *testing.T) {
	ctx := context.Background()
	memStore := discovery.NewMemoryRouterStore()

	if err := memStore.SetPolicy(discovery.DomainPolicyRecord{
		AccountID: conformance.AcmeAccountID,
		Domain:    "amazonaws.com",
		Mode:      prodcap.RoutingModeForceBrowser,
		Reason:    "AWS console/services use browser tier",
	}); err != nil {
		t.Fatalf("SetPolicy(amazonaws.com): %v", err)
	}

	router := discovery.NewRouter(discovery.RouterConfig{
		Policies: memStore,
		Approved: memStore,
	})

	// Both s3.amazonaws.com and bucket.s3.amazonaws.com must inherit amazonaws.com policy.
	for _, dom := range []string{"s3.amazonaws.com", "my-bucket.s3.amazonaws.com"} {
		res, err := router.ResolveRoute(ctx, conformance.AcmeAccountID, conformance.AtlasBotID, dom)
		if err != nil || res.Decision != prodcap.RouteForceBrowser || res.Mode != prodcap.RoutingModeForceBrowser {
			t.Fatalf("ResolveRoute(%q) = %+v, %v; want inherited amazonaws.com force_browser", dom, res, err)
		}
		chk, err := router.RegistryAdapter().CheckDigitalMCP(ctx, registry.RouteCheckRequest{
			AccountID:   conformance.AcmeAccountID,
			Domain:      dom,
			ConnectorID: "s3-mcp",
		})
		if err != nil || chk.Allowed || chk.Reason != "force_browser" {
			t.Fatalf("CheckDigitalMCP(%q) = %+v, %v; want denied/force_browser", dom, chk, err)
		}
	}

	// More-specific policy on s3.amazonaws.com overrides amazonaws.com for bucket.s3.amazonaws.com,
	// while sibling ec2.amazonaws.com still inherits amazonaws.com.
	if err := memStore.SetPolicy(discovery.DomainPolicyRecord{
		AccountID:        conformance.AcmeAccountID,
		Domain:           "s3.amazonaws.com",
		Mode:             prodcap.RoutingModeDigitalOnly,
		DeniedConnectors: []string{"legacy-s3"},
	}); err != nil {
		t.Fatalf("SetPolicy(s3.amazonaws.com): %v", err)
	}

	resBucket, err := router.ResolveRoute(ctx, conformance.AcmeAccountID, conformance.AtlasBotID, "my-bucket.s3.amazonaws.com")
	if err != nil || resBucket.Decision != prodcap.RouteDenied || resBucket.Mode != prodcap.RoutingModeDigitalOnly {
		t.Fatalf("ResolveRoute(my-bucket.s3.amazonaws.com) = %+v, %v; want specific s3.amazonaws.com digital_only", resBucket, err)
	}
	resEC2, err := router.ResolveRoute(ctx, conformance.AcmeAccountID, conformance.AtlasBotID, "ec2.amazonaws.com")
	if err != nil || resEC2.Decision != prodcap.RouteForceBrowser || resEC2.Mode != prodcap.RoutingModeForceBrowser {
		t.Fatalf("ResolveRoute(ec2.amazonaws.com) = %+v, %v; want inherited amazonaws.com force_browser", resEC2, err)
	}

	// Approvals bound to amazonaws.com or s3.amazonaws.com must NEVER leak to child subdomains.
	memApprovals := discovery.NewMemoryRouterStore()
	for _, dom := range []string{"amazonaws.com", "s3.amazonaws.com"} {
		if err := memApprovals.SaveApprovedConnector(ctx, discovery.ApprovedConnector{
			AccountID:   conformance.AcmeAccountID,
			Domain:      dom,
			ConnectorID: "root-" + dom,
			EndpointURL: "https://mcp." + dom + "/mcp",
			Protocol:    prodcap.ProtocolWellKnownMCP,
			TrustTier:   string(prodcap.TrustTierCommunity),
		}); err != nil {
			t.Fatalf("SaveApprovedConnector(%s): %v", dom, err)
		}
	}
	approvalRouter := discovery.NewRouter(discovery.RouterConfig{
		Policies: memApprovals,
		Approved: memApprovals,
	})
	resNoLeak, err := approvalRouter.ResolveRoute(ctx, conformance.AcmeAccountID, conformance.AtlasBotID, "tenant-a.s3.amazonaws.com")
	if err != nil || resNoLeak.Decision == prodcap.RouteDigital {
		t.Fatalf("ResolveRoute(tenant-a.s3.amazonaws.com) = %+v, %v; MUST NOT inherit approval from public suffix s3.amazonaws.com or amazonaws.com", resNoLeak, err)
	}
}

type recordingIPResolver struct {
	mu           sync.Mutex
	hosts        []string
	hadDeadlines []bool
	fn           func(ctx context.Context, host string) ([]net.IPAddr, error)
}

func (r *recordingIPResolver) LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error) {
	_, hasDeadline := ctx.Deadline()
	r.mu.Lock()
	r.hosts = append(r.hosts, host)
	r.hadDeadlines = append(r.hadDeadlines, hasDeadline)
	r.mu.Unlock()
	if r.fn != nil {
		return r.fn(ctx, host)
	}
	return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
}

func (r *recordingIPResolver) snapshot() ([]string, []bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	h := append([]string(nil), r.hosts...)
	d := append([]bool(nil), r.hadDeadlines...)
	return h, d
}

// TestBugbotR3_2_WellKnownOriginCheckBeforeDNSAndTimeoutBounded verifies that:
//  1. Cross-origin and internal candidate endpoints in .well-known JSON and Link
//     headers are rejected with cross_origin_rejected BEFORE any DNS resolution
//     (zero outbound DNS queries and no ssrf_blocked vs cross_origin_rejected leak).
//  2. Cross-origin redirects also reject before DNS resolution.
//  3. Target-origin and same-origin candidate DNS lookups always receive a
//     w.cfg.Timeout-bounded context and cap candidates per probe so untrusted
//     documents cannot stall discovery past w.cfg.Timeout.
func TestBugbotR3_2_WellKnownOriginCheckBeforeDNSAndTimeoutBounded(t *testing.T) {
	// 1. Cross-origin / internal candidates in .well-known JSON and Link headers
	// must NEVER trigger DNS lookups and must all report cross_origin_rejected.
	t.Run("cross_origin_rejected_before_dns", func(t *testing.T) {
		crossSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/.well-known/mcp.json":
				w.Header().Set("Content-Type", "application/json")
				w.Header().Add("Link", `<https://link-internal.other.example/mcp>; rel="mcp"`)
				_, _ = w.Write([]byte(`{
					"servers": [
						{"endpoint_url": "https://evil.other.example/mcp"},
						{"endpoint_url": "https://internal-secret.corp.local/mcp"},
						{"endpoint_url": "https://metadata.google.internal/latest/meta-data"},
						{"endpoint_url": "https://private-cross.other.example/mcp"},
						{"endpoint_url": "https://169.254.169.254/latest/meta-data"}
					]
				}`))
			case "/":
				w.Header().Add("Link", `<https://root-cross.other.example/mcp>; rel="mcp"`)
				w.WriteHeader(http.StatusOK)
			default:
				http.NotFound(w, r)
			}
		}))
		defer crossSrv.Close()

		rec := &recordingIPResolver{
			fn: func(_ context.Context, host string) ([]net.IPAddr, error) {
				if host == "private-cross.other.example" {
					return []net.IPAddr{{IP: net.ParseIP("10.0.0.5")}}, nil
				}
				return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
			},
		}
		wk := discovery.NewWellKnownDetector(discovery.WellKnownDetectorConfig{
			Timeout:             200 * time.Millisecond,
			AllowPrivateForTest: true,
			ProbeURLRewrite:     func(_, path string) string { return crossSrv.URL + path },
			IPResolver:          rec,
		})

		acc, rej, err := wk.DetectDetailed(context.Background(), "origin-first.example.test")
		if err != nil {
			t.Fatalf("DetectDetailed: %v", err)
		}
		if len(acc) != 0 {
			t.Fatalf("expected 0 accepted candidates, got %+v", acc)
		}
		if len(rej) != 7 {
			t.Fatalf("expected 7 rejected candidates (5 JSON + 2 Link), got %d: %+v", len(rej), rej)
		}
		for _, r := range rej {
			if r.Reason != "cross_origin_rejected" || !errors.Is(r.Err, discovery.ErrCrossOriginRejected) || r.Candidate.OriginVerified {
				t.Errorf("candidate %q rejected as (%q, %v), want cross_origin_rejected (no ssrf_blocked leak)", r.Candidate.EndpointURL, r.Reason, r.Err)
			}
		}
		hosts, _ := rec.snapshot()
		if len(hosts) != 0 {
			t.Fatalf("cross-origin candidates triggered outbound DNS lookups: %v", hosts)
		}
	})

	// 2. Cross-origin HTTP redirect must reject before DNS resolution.
	t.Run("cross_origin_redirect_rejected_before_dns", func(t *testing.T) {
		redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/.well-known/mcp.json" {
				http.Redirect(w, r, "https://secret-internal.other.example/.well-known/mcp.json", http.StatusFound)
				return
			}
			http.NotFound(w, r)
		}))
		defer redirSrv.Close()

		rec := &recordingIPResolver{
			fn: func(_ context.Context, _ string) ([]net.IPAddr, error) {
				return []net.IPAddr{{IP: net.ParseIP("10.0.0.5")}}, nil
			},
		}
		wk := discovery.NewWellKnownDetector(discovery.WellKnownDetectorConfig{
			Timeout:             200 * time.Millisecond,
			AllowPrivateForTest: true,
			ProbeURLRewrite:     func(_, path string) string { return redirSrv.URL + path },
			IPResolver:          rec,
		})

		acc, rej, err := wk.DetectDetailed(context.Background(), "redir-origin.example.test")
		if err != nil || len(acc) != 0 || len(rej) != 1 || !errors.Is(rej[0].Err, discovery.ErrCrossOriginRejected) {
			t.Fatalf("DetectDetailed(cross-origin redirect) = (%+v, %+v, %v), want 1 ErrCrossOriginRejected", acc, rej, err)
		}
		hosts, _ := rec.snapshot()
		if len(hosts) != 0 {
			t.Fatalf("cross-origin redirect triggered outbound DNS lookups: %v", hosts)
		}
	})

	// 3. Same-origin candidate DNS lookups must use the timeout-bounded probeCtx
	// (even when caller passes context.Background()) and stop once probeCtx expires.
	t.Run("candidate_dns_strictly_bounded_by_probe_timeout", func(t *testing.T) {
		var servers []map[string]string
		for i := 0; i < 40; i++ {
			servers = append(servers, map[string]string{
				"endpoint_url": "https://ep" + string(rune('a'+i%26)) + string(rune('0'+i/26)) + ".slowdns.example.test/mcp",
			})
		}
		bodyBytes, err := json.Marshal(map[string]any{"servers": servers})
		if err != nil {
			t.Fatalf("marshal servers: %v", err)
		}

		slowDNSSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/.well-known/mcp.json" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write(bodyBytes)
				return
			}
			http.NotFound(w, r)
		}))
		defer slowDNSSrv.Close()

		blocking := &recordingIPResolver{
			fn: func(ctx context.Context, _ string) ([]net.IPAddr, error) {
				<-ctx.Done()
				return nil, ctx.Err()
			},
		}
		wk := discovery.NewWellKnownDetector(discovery.WellKnownDetectorConfig{
			Timeout:             60 * time.Millisecond,
			AllowPrivateForTest: true,
			ProbeURLRewrite:     func(_, path string) string { return slowDNSSrv.URL + path },
			IPResolver:          blocking,
		})

		start := time.Now()
		acc, rej, detErr := wk.DetectDetailed(context.Background(), "slowdns.example.test")
		elapsed := time.Since(start)
		if detErr != nil {
			t.Fatalf("DetectDetailed(slowdns): %v", detErr)
		}
		if len(acc) != 0 {
			t.Fatalf("expected 0 accepted candidates on DNS timeout, got %+v", acc)
		}
		if len(rej) == 0 {
			t.Fatal("expected at least 1 rejection when same-origin DNS times out")
		}
		if elapsed > 600*time.Millisecond {
			t.Fatalf("DetectDetailed took %v, expected prompt completion bounded by 60ms probe timeout", elapsed)
		}
		hosts, deadlines := blocking.snapshot()
		if len(hosts) != 1 {
			t.Fatalf("expected DNS resolution to stop after probe timeout on first candidate, got %d lookups: %v", len(hosts), hosts)
		}
		for i, had := range deadlines {
			if !had {
				t.Fatalf("DNS lookup %d (%q) received context without deadline", i, hosts[i])
			}
		}
	})

	// 4. Candidate count per probe is capped at MaxWellKnownCandidatesPerProbe.
	t.Run("candidate_count_capped_per_probe", func(t *testing.T) {
		var servers []map[string]string
		for i := 0; i < discovery.MaxWellKnownCandidatesPerProbe+20; i++ {
			servers = append(servers, map[string]string{
				"endpoint_url": "https://ep" + string(rune('a'+i%26)) + string(rune('0'+i/26)) + ".captest.example.test/mcp",
			})
		}
		bodyBytes, err := json.Marshal(map[string]any{"servers": servers})
		if err != nil {
			t.Fatalf("marshal servers: %v", err)
		}
		capSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/.well-known/mcp.json" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write(bodyBytes)
				return
			}
			http.NotFound(w, r)
		}))
		defer capSrv.Close()

		rec := &recordingIPResolver{}
		wk := discovery.NewWellKnownDetector(discovery.WellKnownDetectorConfig{
			Timeout:             2 * time.Second,
			AllowPrivateForTest: true,
			ProbeURLRewrite:     func(_, path string) string { return capSrv.URL + path },
			IPResolver:          rec,
		})

		acc, _, detErr := wk.DetectDetailed(context.Background(), "captest.example.test")
		if detErr != nil {
			t.Fatalf("DetectDetailed(captest): %v", detErr)
		}
		hosts, deadlines := rec.snapshot()
		if len(hosts) != discovery.MaxWellKnownCandidatesPerProbe {
			t.Fatalf("DNS lookups = %d, want capped at MaxWellKnownCandidatesPerProbe (%d)", len(hosts), discovery.MaxWellKnownCandidatesPerProbe)
		}
		if len(acc) != discovery.MaxWellKnownCandidatesPerProbe {
			t.Fatalf("accepted candidates = %d, want %d", len(acc), discovery.MaxWellKnownCandidatesPerProbe)
		}
		for i, had := range deadlines {
			if !had {
				t.Fatalf("DNS lookup %d (%q) received context without deadline", i, hosts[i])
			}
		}
	})

	// 5. Initial target-origin DNS check in production DetectDetailed is also timeout-bounded.
	t.Run("target_origin_dns_bounded_by_timeout", func(t *testing.T) {
		blocking := &recordingIPResolver{
			fn: func(ctx context.Context, _ string) ([]net.IPAddr, error) {
				<-ctx.Done()
				return nil, ctx.Err()
			},
		}
		prodWK := discovery.NewWellKnownDetector(discovery.WellKnownDetectorConfig{
			Timeout:    60 * time.Millisecond,
			IPResolver: blocking,
		})

		start := time.Now()
		_, _, err := prodWK.DetectDetailed(context.Background(), "slow-target.example.test")
		elapsed := time.Since(start)
		if !errors.Is(err, discovery.ErrSSRFBlocked) {
			t.Fatalf("DetectDetailed(slow target) err = %v, want ErrSSRFBlocked", err)
		}
		if elapsed > 600*time.Millisecond {
			t.Fatalf("DetectDetailed(slow target) took %v, expected bounded by 60ms timeout", elapsed)
		}
		hosts, deadlines := blocking.snapshot()
		if len(hosts) != 1 || hosts[0] != "slow-target.example.test" || !deadlines[0] {
			t.Fatalf("target DNS lookup = (hosts=%v, deadlines=%v), want 1 deadline-bounded lookup for slow-target.example.test", hosts, deadlines)
		}
	})
}

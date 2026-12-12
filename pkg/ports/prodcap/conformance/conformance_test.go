package conformance_test

import (
	"context"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap/conformance"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap/fake"
)

type fixedClock struct{ t time.Time }

func (c fixedClock) Now() time.Time                         { return c.t }
func (c fixedClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// TestAC3_AllProdcapConformanceSuitesPassOnFakes executes every reusable
// conformance suite across all 9 pkg/ports/prodcap interfaces backed by
// pkg/ports/prodcap/fake.
func TestAC3_AllProdcapConformanceSuitesPassOnFakes(t *testing.T) {
	now := time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)
	clk := fixedClock{t: now}

	t.Run("VersionPolicyStore", func(t *testing.T) {
		conformance.RunVersionPolicyStoreSuite(t, func(*testing.T) prodcap.VersionPolicyStore {
			return fake.NewVersionPolicyStore(clk)
		})
	})

	t.Run("IntegrationCatalog", func(t *testing.T) {
		conformance.RunIntegrationCatalogSuite(t, func(*testing.T) prodcap.IntegrationCatalog {
			return fake.NewIntegrationCatalog(prodcap.IntegrationTemplate{
				ID:                 "top20-linear",
				Slug:               "linear",
				VendorName:         "Linear",
				DisplayName:        "Linear",
				Category:           "Engineering",
				Description:        "Issue tracking and sprint cycles",
				DomainPatterns:     []string{"linear.app"},
				ConnectorKind:      prodcap.ConnectorKindTop20,
				EndpointURL:        "https://mcp.linear.app/mcp",
				Transport:          prodcap.TransportStreamableHTTP,
				AuthMethod:         prodcap.AuthMethodOAuth21,
				TrustTier:          prodcap.TrustTierVerifiedVendor,
				DefaultScopes:      []string{"read", "issues:write"},
				RequiredSecretRefs: []string{"oauth_client"},
				ToolAnnotations: map[string]prodcap.ToolAnnotation{
					"list_issues": {ReadOnlyHint: true},
				},
				PolicyDefaults: map[string]string{"write": "ask"},
			})
		}, "top20-linear")
	})

	t.Run("IntegrationDetector", func(t *testing.T) {
		conformance.RunIntegrationDetectorSuite(t, func(*testing.T) prodcap.IntegrationDetector {
			det := fake.NewIntegrationDetector("well_known_mcp")
			det.SetCandidates("linear.app", prodcap.DiscoveredCandidate{
				Domain:         "linear.app",
				Protocol:       prodcap.ProtocolWellKnownMCP,
				EndpointURL:    "https://mcp.linear.app/mcp",
				VendorName:     "Linear",
				Transport:      prodcap.TransportStreamableHTTP,
				AuthMethod:     prodcap.AuthMethodOAuth21,
				OriginVerified: true,
				TrustTier:      string(prodcap.TrustTierVerifiedVendor),
			})
			return det
		}, "linear.app")
	})

	t.Run("DNSResolver", func(t *testing.T) {
		conformance.RunDNSResolverSuite(t, func(*testing.T) prodcap.DNSResolver {
			r := fake.NewDNSResolver()
			r.SetTXT("_mcp.linear.app", "v=mcp1; endpoint=https://mcp.linear.app/mcp; transport=streamable_http")
			r.SetSRV("mcp", "tcp", "linear.app", &prodcap.SRVRecord{
				Target:   "mcp.linear.app.",
				Port:     443,
				Priority: 10,
				Weight:   5,
			})
			return r
		}, "_mcp.linear.app", "mcp", "tcp", "linear.app")
	})

	t.Run("IntegrationRouter", func(t *testing.T) {
		conformance.RunIntegrationRouterSuite(t, conformance.IntegrationRouterFixture{
			NewRouter: func(*testing.T) prodcap.IntegrationRouter {
				det := fake.NewIntegrationDetector("directory")
				det.SetCandidates("linear.app", prodcap.DiscoveredCandidate{
					Domain:         "linear.app",
					Protocol:       prodcap.ProtocolCloudDirectory,
					EndpointURL:    "https://mcp.linear.app/mcp",
					VendorName:     "Linear",
					OriginVerified: true,
					TrustTier:      string(prodcap.TrustTierVerifiedVendor),
				})
				det.SetCandidates("poppy-demo.example.test", prodcap.DiscoveredCandidate{
					Domain:         "poppy-demo.example.test",
					Protocol:       prodcap.ProtocolPoppy,
					EndpointURL:    "https://poppy-demo.example.test/mcp",
					VendorName:     "Poppy Demo",
					OriginVerified: true,
					TrustTier:      string(prodcap.TrustTierCommunity),
				})
				r := fake.NewIntegrationRouter(det)
				r.SetPolicy(fake.DomainPolicySpec{
					AccountID:   conformance.AcmeAccountID,
					Domain:      "linear.app",
					RoutingMode: prodcap.RoutingModeDigitalPreferred,
				})
				r.SetPolicy(fake.DomainPolicySpec{
					AccountID:   conformance.AcmeAccountID,
					Domain:      "poppy-demo.example.test",
					RoutingMode: prodcap.RoutingModeAskOnDiscover,
				})
				r.SetPolicy(fake.DomainPolicySpec{
					AccountID:   conformance.AcmeAccountID,
					Domain:      "legacy-portal.example.test",
					RoutingMode: prodcap.RoutingModeForceBrowser,
				})
				r.SetPolicy(fake.DomainPolicySpec{
					AccountID:   conformance.AcmeAccountID,
					Domain:      "strict-api.example.test",
					RoutingMode: prodcap.RoutingModeDigitalOnly,
				})
				return r
			},
			DigitalDomain:      "linear.app",
			AskDomain:          "poppy-demo.example.test",
			ForceBrowserDomain: "legacy-portal.example.test",
			DigitalOnlyDenied:  "strict-api.example.test",
		})
	})

	t.Run("ResearchGatherer", func(t *testing.T) {
		conformance.RunResearchGathererSuite(t, func(*testing.T) prodcap.ResearchGatherer {
			return fake.NewResearchGatherer(clk)
		})
	})

	t.Run("RoutineOrchestrator", func(t *testing.T) {
		conformance.RunRoutineOrchestratorSuite(t, func(*testing.T) prodcap.RoutineOrchestrator {
			return fake.NewRoutineOrchestrator(clk)
		})
	})

	t.Run("MFABroker", func(t *testing.T) {
		conformance.RunMFABrokerSuite(t, conformance.MFABrokerFixture{
			NewBroker: func(*testing.T) prodcap.MFABroker {
				b := fake.NewMFABroker(clk)
				b.SetPolicy(fake.MFAPolicySpec{
					AccountID:              conformance.AcmeAccountID,
					Domain:                 "github.com",
					PreferLocalHostProfile: false,
					VaultTOTPSecretID:      "01J0CRD0000000000000000001",
					MaxAttempts:            3,
				})
				b.SetPolicy(fake.MFAPolicySpec{
					AccountID:          conformance.AcmeAccountID,
					Domain:             "portal.example.test",
					AllowMailOTPMatch:  true,
					OTPSenderAllowlist: []string{"noreply@portal.example.test"},
					OTPWindowSec:       120,
					MaxAttempts:        3,
				})
				return b
			},
			TOTPDomain:       "github.com",
			TOTPSecretID:     "01J0CRD0000000000000000001",
			MailOTPDomain:    "portal.example.test",
			AllowedSender:    "noreply@portal.example.test",
			DisallowedSender: "spoof@evil.example.test",
			Now:              now,
		})
	})

	t.Run("CacheManager", func(t *testing.T) {
		const deviceID = "01J0DEV0000000000000000001"
		conformance.RunCacheManagerSuite(t, conformance.CacheManagerFixture{
			NewManager: func(t *testing.T) prodcap.CacheManager {
				m := fake.NewCacheManager(clk)
				ctx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)
				objs := []prodcap.StorageObject{
					{
						DeviceID:       deviceID,
						BlobSHA:        "sha256:oldest",
						Category:       prodcap.CategoryArtifacts,
						Tier:           prodcap.StorageTierLocalCache,
						SizeBytes:      600,
						CloudSynced:    true,
						LastAccessedAt: now.Add(-3 * time.Hour),
					},
					{
						DeviceID:       deviceID,
						BlobSHA:        "sha256:pinned",
						Category:       prodcap.CategoryRecordings,
						Tier:           prodcap.StorageTierLocalCache,
						SizeBytes:      500,
						Pinned:         true,
						CloudSynced:    true,
						LastAccessedAt: now.Add(-2 * time.Hour),
					},
					{
						DeviceID:       deviceID,
						BlobSHA:        "sha256:newest",
						Category:       prodcap.CategoryBrowserCache,
						Tier:           prodcap.StorageTierLocalCache,
						SizeBytes:      400,
						CloudSynced:    true,
						LastAccessedAt: now.Add(-1 * time.Hour),
					},
				}
				for _, obj := range objs {
					if err := m.PutObject(ctx, obj); err != nil {
						t.Fatalf("seed PutObject: %v", err)
					}
				}
				return m
			},
			DeviceID:       deviceID,
			PinnedBlobSHA:  "sha256:pinned",
			OldestBlobSHA:  "sha256:oldest",
			NewestBlobSHA:  "sha256:newest",
			CapForEviction: 1000,
		})
	})
}

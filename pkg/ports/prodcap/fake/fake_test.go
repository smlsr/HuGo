package fake_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap/fake"
)

func TestFakesConcurrentSafety(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "01J0ACME000000000000000001")
	vp := fake.NewVersionPolicyStore(nil)
	cat := fake.NewIntegrationCatalog(prodcap.IntegrationTemplate{
		ID:            "top20-github",
		Slug:          "github",
		VendorName:    "GitHub",
		DisplayName:   "GitHub",
		ConnectorKind: prodcap.ConnectorKindTop20,
		EndpointURL:   "https://api.githubcopilot.com/mcp/",
		Transport:     prodcap.TransportStreamableHTTP,
		AuthMethod:    prodcap.AuthMethodOAuth21,
		TrustTier:     prodcap.TrustTierVerifiedVendor,
	})
	det := fake.NewIntegrationDetector("concurrent")
	det.SetCandidates("github.com", prodcap.DiscoveredCandidate{
		Domain:         "github.com",
		Protocol:       prodcap.ProtocolCloudDirectory,
		EndpointURL:    "https://api.githubcopilot.com/mcp/",
		OriginVerified: true,
		TrustTier:      string(prodcap.TrustTierVerifiedVendor),
	})
	dns := fake.NewDNSResolver()
	dns.SetTXT("_mcp.github.com", "v=mcp1")
	router := fake.NewIntegrationRouter(det)
	gath := fake.NewResearchGatherer(nil)
	orch := fake.NewRoutineOrchestrator(nil)
	mfa := fake.NewMFABroker(nil)
	cache := fake.NewCacheManager(nil)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_ = vp.UpsertPolicy(ctx, prodcap.ClientVersionPolicy{
				Platform:            prodcap.AllPlatforms[idx%len(prodcap.AllPlatforms)],
				MinSupportedVersion: "1.0.0",
				RecommendedVersion:  "1.2.0",
				UpdateURL:           "https://hugo.localtest.me/update",
				UpdatedBy:           "owner@acme.test",
			})
			_, _ = cat.ListTop20(ctx)
			_, _ = det.Detect(ctx, "github.com")
			_, _ = dns.LookupTXT(ctx, "_mcp.github.com")
			_, _ = router.ResolveRoute(ctx, "01J0ACME000000000000000001", "bot-1", "github.com")
			b, err := gath.StartBundle(ctx, prodcap.StartBundleRequest{
				BotID: "bot-1",
				Title: fmt.Sprintf("Bundle %d", idx),
				Query: "concurrent query",
			})
			if err == nil {
				_, _ = gath.CompileDeliverable(ctx, b.ID, prodcap.ArtifactFormatMD)
			}
			_, _ = orch.ExecuteDAG(ctx, prodcap.DAGExecuteRequest{
				RoutineID: "rtn-1",
				FireID:    fmt.Sprintf("fire-%d", idx),
				Steps: []prodcap.DAGStepSpec{
					{StepKey: "s1", Title: "S1", StepOrder: 1, OnFailure: prodcap.StepFailureContinue},
				},
			})
			_, _ = mfa.ResolveStrategy(ctx, prodcap.MFAStrategyRequest{
				AccountID:           "01J0ACME000000000000000001",
				Domain:              "icloud.com",
				HasLocalHostProfile: true,
			})
			_ = cache.PutObject(ctx, prodcap.StorageObject{
				DeviceID:       "dev-1",
				BlobSHA:        fmt.Sprintf("sha256:blob-%d", idx),
				Category:       prodcap.CategoryArtifacts,
				Tier:           prodcap.StorageTierLocalCache,
				SizeBytes:      128,
				CloudSynced:    true,
				LastAccessedAt: time.Now().UTC(),
			})
			_, _ = cache.Summary(ctx, "dev-1")
		}(i)
	}
	wg.Wait()
}

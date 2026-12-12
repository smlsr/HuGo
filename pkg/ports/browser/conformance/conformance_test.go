package conformance_test

import (
	"testing"

	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/browser/conformance"
	"github.com/hugo-ai/hugo/pkg/ports/browser/fake"
)

// TestAC1_BrowserBackendAndRouterConformanceSuite verifies AC1:
// Given pkg/ports/browser/conformance, when run against pkg/ports/browser/fake,
// then all BrowserBackendKind fakes, FakeBrowserRouter, and tenant-scoped repos
// pass ref-stability, sensitive-input masking, non-loopback refusal, and tenant-isolation checks.
func TestAC1_BrowserBackendAndRouterConformanceSuite(t *testing.T) {
	for _, kind := range ports.AllBrowserBackendKinds() {
		kind := kind
		t.Run("backend/"+string(kind), func(t *testing.T) {
			conformance.RunBackendSuite(t, conformance.BackendSuite{
				NewBackend: func(t *testing.T) ports.BrowserBackend {
					opts := []fake.BackendOption{fake.WithEnabled(true)}
					if kind == ports.BrowserBackendChromeDevToolsMCP {
						opts = append(opts, fake.WithDefaultTabs([]ports.BrowserTab{
							{ID: "tab-portal", URL: "https://portal.acme.test/login", Origin: "https://portal.acme.test", Title: "Acme Portal", Active: true},
							{ID: "tab-personal", URL: "https://mail.personal.test/inbox", Origin: "https://mail.personal.test", Title: "Personal Mail"},
							{ID: "tab-bank", URL: "https://secure.chase.com/web/auth", Origin: "https://secure.chase.com", Title: "Chase Bank"},
						}))
					}
					return fake.NewBackend(kind, opts...)
				},
			})
		})
	}

	t.Run("router", func(t *testing.T) {
		conformance.RunRouterSuite(t, conformance.RouterSuite{
			NewRouter: func(t *testing.T) (ports.BrowserRouter, ports.BrowserRoutingRepo, ports.BrowserBackendConfigRepo) {
				routingRepo := fake.NewRoutingRepo()
				backendRepo := fake.NewBackendConfigRepo()
				return fake.NewRouter(routingRepo, backendRepo), routingRepo, backendRepo
			},
		})
	})

	t.Run("backend_config_repo", func(t *testing.T) {
		conformance.RunBackendConfigRepoSuite(t, func(t *testing.T) ports.BrowserBackendConfigRepo {
			return fake.NewBackendConfigRepo()
		})
	})

	t.Run("routing_repo", func(t *testing.T) {
		conformance.RunRoutingRepoSuite(t, func(t *testing.T) ports.BrowserRoutingRepo {
			return fake.NewRoutingRepo()
		})
	})
}

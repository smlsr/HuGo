package fake_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/browser/fake"
)

// TestAC3_FakeConcurrencyAndGuardrails verifies thread-safety under -race,
// disabled-by-default chrome-devtools-mcp, tab consent filtering without leaking
// unconsented tabs, screenshot_mode=disabled refusal, and persistent context reuse.
func TestAC3_FakeConcurrencyAndGuardrails(t *testing.T) {
	ctx := context.Background()

	t.Run("devtools_disabled_by_default_and_tab_filtering", func(t *testing.T) {
		defaultDevTools := fake.NewBackend(ports.BrowserBackendChromeDevToolsMCP)
		if _, err := defaultDevTools.Open(ctx, ports.BrowserOpenRequest{
			LocalOptInEnabled: true,
			EndpointURL:       "http://127.0.0.1:9222",
		}); !errors.Is(err, ports.ErrBrowserBackendDisabled) {
			t.Fatalf("Open(default disabled devtools) error = %v, want ErrBrowserBackendDisabled", err)
		}

		enabledDevTools := fake.NewBackend(
			ports.BrowserBackendChromeDevToolsMCP,
			fake.WithEnabled(true),
			fake.WithDefaultTabs([]ports.BrowserTab{
				{ID: "tab-allow", URL: "https://portal.acme.test/app", Origin: "https://portal.acme.test", Title: "Acme Portal", Active: true},
				{ID: "tab-unconsented", URL: "https://private.personal.test/secret", Origin: "https://private.personal.test", Title: "Personal Secret"},
				{ID: "tab-bank", URL: "https://secure.chase.com/account", Origin: "https://secure.chase.com", Title: "Bank"},
			}),
		)
		defer func() { _ = enabledDevTools.Close() }()

		sess, err := enabledDevTools.Open(ctx, ports.BrowserOpenRequest{
			LocalOptInEnabled: true,
			EndpointURL:       "http://127.0.0.1:9222",
			OriginAllowlist:   []string{"https://portal.acme.test"},
			TabAllowlist:      []string{"tab-allow"},
		})
		if err != nil {
			t.Fatalf("Open(enabled devtools) error = %v", err)
		}
		defer func() { _ = sess.Close() }()

		tabs, err := sess.Tabs(ctx)
		if err != nil {
			t.Fatalf("Tabs() error = %v", err)
		}
		if len(tabs) != 1 || tabs[0].ID != "tab-allow" {
			t.Fatalf("Tabs() = %+v, want only tab-allow", tabs)
		}

		if _, err := sess.Navigate(ctx, "https://private.personal.test/secret", ports.BrowserNavigateOpts{}); !errors.Is(err, ports.ErrTabConsentRequired) {
			t.Fatalf("Navigate(unconsented origin) error = %v, want ErrTabConsentRequired", err)
		}
	})

	t.Run("screenshot_disabled_and_persistent_context_reuse", func(t *testing.T) {
		bb := fake.NewBackend(ports.BrowserBackendBrowserbaseMCP)
		defer func() { _ = bb.Close() }()

		req := ports.BrowserOpenRequest{
			AccountID:         "acct-acme",
			BotID:             "bot-atlas",
			SiteOrigin:        "https://app.strict-partner.test",
			PersistentContext: true,
			ScreenshotMode:    ports.BrowserScreenshotDisabled,
		}
		s1, err := bb.Open(ctx, req)
		if err != nil {
			t.Fatalf("first Open() error = %v", err)
		}
		if _, err := s1.Screenshot(ctx, ports.BrowserScreenshotOpts{}); !errors.Is(err, ports.ErrScreenshotDisabled) {
			t.Fatalf("Screenshot(disabled) error = %v, want ErrScreenshotDisabled", err)
		}
		ctxID1 := s1.RemoteContextID()
		_ = s1.Close()

		s2, err := bb.Open(ctx, req)
		if err != nil {
			t.Fatalf("second Open() error = %v", err)
		}
		defer func() { _ = s2.Close() }()
		if s2.RemoteContextID() == "" || s2.RemoteContextID() != ctxID1 {
			t.Fatalf("persistent context not reused: first=%q second=%q", ctxID1, s2.RemoteContextID())
		}
	})

	t.Run("concurrent_sessions_and_repos_race_free", func(t *testing.T) {
		backend := fake.NewBackend(ports.BrowserBackendPlaywrightMCP)
		defer func() { _ = backend.Close() }()
		routingRepo := fake.NewRoutingRepo()
		backendRepo := fake.NewBackendConfigRepo()
		router := fake.NewRouter(routingRepo, backendRepo)
		acctCtx := ports.WithAccount(ctx, "acct-acme")

		if err := routingRepo.PutOrgPolicy(acctCtx, ports.BrowserRoutingPolicy{
			ID:              "pol-acme",
			Mode:            ports.BrowserRoutingModeAuto,
			OfflineFallback: ports.BrowserOfflineQueueAndNotify,
			SnapshotFirst:   true,
			ScreenshotMode:  ports.BrowserScreenshotOnDemand,
		}, 0); err != nil {
			t.Fatalf("PutOrgPolicy() error = %v", err)
		}

		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, err := router.Resolve(acctCtx, ports.RouteRequest{
					URL:        "https://docs.example.test/start",
					HostOnline: true,
				}); err != nil {
					t.Errorf("concurrent Resolve() error = %v", err)
					return
				}
				sess, err := backend.Open(acctCtx, ports.BrowserOpenRequest{
					AccountID: "acct-acme",
					BotID:     "bot-atlas",
				})
				if err != nil {
					t.Errorf("concurrent Open() error = %v", err)
					return
				}
				defer func() { _ = sess.Close() }()
				if _, err := sess.Navigate(acctCtx, "https://docs.example.test/start", ports.BrowserNavigateOpts{}); err != nil {
					t.Errorf("concurrent Navigate() error = %v", err)
				}
				if _, err := sess.Snapshot(acctCtx, ports.BrowserSnapshotOpts{}); err != nil {
					t.Errorf("concurrent Snapshot() error = %v", err)
				}
			}()
		}
		wg.Wait()
	})
}

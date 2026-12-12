package router_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	_ "modernc.org/sqlite"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo-fakes/browsermcp"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/browser/cloudmcp"
	"github.com/hugo-ai/hugo/internal/browser/router"
	cloudapp "github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/store/browserbackends"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/browser/conformance"
	browserfake "github.com/hugo-ai/hugo/pkg/ports/browser/fake"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

func newTestLogger(buf *bytes.Buffer) *slog.Logger {
	return telemetry.NewLogger("browser-router-test",
		telemetry.WithLogOutput(buf),
		telemetry.WithLogMinLevel(slog.LevelDebug),
		telemetry.WithDisableOTelLogBridge(),
	)
}

func newTestMeter(t *testing.T) (*sdkmetric.ManualReader, *sdkmetric.MeterProvider) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })
	return reader, mp
}

func newTestTracer(t *testing.T) (*tracetest.InMemoryExporter, *sdktrace.TracerProvider) {
	t.Helper()
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })
	return exp, tp
}

// openSQLiteBrowserStore creates a real migrated SQLite bot DB backed by
// internal/store/browserbackends so conformance and integration tests exercise
// real SQLite persistence alongside in-memory fakes.
func openSQLiteBrowserStore(t *testing.T) *browserbackends.Store {
	t.Helper()
	ctx := context.Background()
	dsn := filepath.Join(t.TempDir(), "router_test.db")
	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	sqlDB.SetMaxOpenConns(1)

	runner, err := migrate.NewBot(sqlDB)
	if err != nil {
		t.Fatalf("migrate.NewBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		t.Fatalf("runner.Up: %v", err)
	}

	// Seed accounts and bots referenced by foreign keys in 0003_browser_backends.sql.
	now := time.Now().UTC().Format(time.RFC3339)
	for _, b := range []struct {
		id   string
		acct string
		name string
	}{
		{"bot-atlas", "acct-acme", "atlas"},
		{"bot-globex", "acct-globex", "globex-bot"},
	} {
		if _, err := sqlDB.ExecContext(ctx,
			`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at)
			 VALUES (?, ?, ?, 'help', '["claude"]', 'local', 'ask', 1, 1, ?)`,
			b.id, b.acct, b.name, now,
		); err != nil {
			t.Fatalf("seed sqlite bot %s: %v", b.id, err)
		}
	}

	st, err := browserbackends.OpenSQLDB(sqlDB, browserbackends.DialectSQLite)
	if err != nil {
		t.Fatalf("browserbackends.OpenSQLDB: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// TestConformance_RouterSuite runs pkg/ports/browser/conformance.RunRouterSuite
// against internal/browser/router backed by both in-memory fakes and SQLite.
func TestConformance_RouterSuite(t *testing.T) {
	t.Run("memory_repos", func(t *testing.T) {
		conformance.RunRouterSuite(t, conformance.RouterSuite{
			NewRouter: func(t *testing.T) (ports.BrowserRouter, ports.BrowserRoutingRepo, ports.BrowserBackendConfigRepo) {
				routing := browserfake.NewRoutingRepo()
				backends := browserfake.NewBackendConfigRepo()
				r := router.New(router.Config{
					RoutingRepo:       routing,
					BackendConfigRepo: backends,
				})
				return r, routing, backends
			},
		})
	})

	t.Run("sqlite_browserbackends_repos", func(t *testing.T) {
		conformance.RunRouterSuite(t, conformance.RouterSuite{
			NewRouter: func(t *testing.T) (ports.BrowserRouter, ports.BrowserRoutingRepo, ports.BrowserBackendConfigRepo) {
				st := openSQLiteBrowserStore(t)
				r := router.New(router.Config{
					RoutingRepo:       st.Routing(),
					BackendConfigRepo: st.Backends(),
					Sessions:          st.Sessions(),
				})
				return r, st.Routing(), st.Backends()
			},
		})
	})
}

// TestAC1_OrgLockedRuleBeatsBotOverrideAndRoutesStrictlyToLocalPersistentMCP covers AC1:
// Given org locked rule `*.corp.acme.test -> local_only` and a bot override
// attempting `cloud_stealth` (both bot policy and bot domain rule), when Resolve
// runs, then the org locked rule wins and routes strictly to
// `playwright-persistent-mcp` on local `hugod`.
func TestAC1_OrgLockedRuleBeatsBotOverrideAndRoutesStrictlyToLocalPersistentMCP(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-acme")
	routing := browserfake.NewRoutingRepo()
	backends := browserfake.NewBackendConfigRepo()

	orgPol := ports.BrowserRoutingPolicy{
		ID:              "pol-org-acme",
		Mode:            ports.BrowserRoutingModeAuto,
		OfflineFallback: ports.BrowserOfflineQueueAndNotify,
		SnapshotFirst:   true,
		ScreenshotMode:  ports.BrowserScreenshotOnDemand,
	}
	if err := routing.PutOrgPolicy(ctx, orgPol, 0); err != nil {
		t.Fatalf("PutOrgPolicy: %v", err)
	}
	if err := routing.ReplaceRules(ctx, orgPol.ID, []ports.BrowserRoutingRule{
		{
			ID:              "rule-org-unlocked-public",
			Priority:        5,
			DomainPattern:   "*.partner.acme.test",
			Mode:            ports.BrowserRoutingModeCloudStateless,
			OfflineFallback: ports.BrowserOfflineQueueAndNotify,
			Locked:          false,
		},
		{
			ID:              "rule-corp-locked",
			Priority:        10,
			DomainPattern:   "*.corp.acme.test",
			Mode:            ports.BrowserRoutingModeLocalOnly,
			BackendOrder:    []ports.BrowserBackendKind{ports.BrowserBackendPlaywrightPersistentMCP},
			OfflineFallback: ports.BrowserOfflineQueueAndNotify,
			Locked:          true,
		},
	}); err != nil {
		t.Fatalf("ReplaceRules(org): %v", err)
	}

	// Bot attempts to override both via bot policy AND higher-priority bot domain rule.
	botPol := ports.BrowserRoutingPolicy{
		ID:              "pol-bot-atlas",
		BotID:           "bot-atlas",
		Mode:            ports.BrowserRoutingModeCloudStealth,
		BackendOrder:    []ports.BrowserBackendKind{ports.BrowserBackendBrowserbaseMCP, ports.BrowserBackendKernelMCP},
		OfflineFallback: ports.BrowserOfflineFallbackCloudStealth,
		SnapshotFirst:   true,
		ScreenshotMode:  ports.BrowserScreenshotOnDemand,
	}
	if err := routing.PutBotPolicy(ctx, botPol, 0); err != nil {
		t.Fatalf("PutBotPolicy: %v", err)
	}
	if err := routing.ReplaceRules(ctx, botPol.ID, []ports.BrowserRoutingRule{
		{
			ID:              "rule-bot-override-corp",
			Priority:        1,
			DomainPattern:   "*.corp.acme.test",
			Mode:            ports.BrowserRoutingModeCloudStealth,
			BackendOrder:    []ports.BrowserBackendKind{ports.BrowserBackendBrowserbaseMCP},
			OfflineFallback: ports.BrowserOfflineQueueAndNotify,
		},
		{
			ID:              "rule-bot-override-unlocked-partner",
			Priority:        2,
			DomainPattern:   "*.partner.acme.test",
			Mode:            ports.BrowserRoutingModeCloudStealth,
			BackendOrder:    []ports.BrowserBackendKind{ports.BrowserBackendKernelMCP},
			OfflineFallback: ports.BrowserOfflineFallbackCloudStealth,
		},
	}); err != nil {
		t.Fatalf("ReplaceRules(bot): %v", err)
	}

	r := router.New(router.Config{
		RoutingRepo:       routing,
		BackendConfigRepo: backends,
	})

	// Org locked rule MUST beat bot rule, bot policy, and PreferredBackend hint.
	dec, err := r.Resolve(ctx, ports.RouteRequest{
		BotID:            "bot-atlas",
		URL:              "https://hr.corp.acme.test/payroll",
		HostOnline:       true,
		PreferredBackend: ports.BrowserBackendBrowserbaseMCP,
	})
	if err != nil {
		t.Fatalf("Resolve(locked corp): %v", err)
	}
	if dec.MatchedScope != router.ScopeOrgLockedRule || dec.MatchedRuleID != "rule-corp-locked" || !dec.Locked {
		t.Fatalf("unexpected match metadata: %+v", dec)
	}
	if dec.Mode != ports.BrowserRoutingModeLocalOnly || dec.Tier != ports.BrowserTierLocalPortal {
		t.Fatalf("got mode=%q tier=%q, want local_only / tier2_local_portal", dec.Mode, dec.Tier)
	}
	if dec.BackendKind != ports.BrowserBackendPlaywrightPersistentMCP || dec.RunsOn != ports.BrowserRunsOnHost {
		t.Fatalf("got backend=%q runs_on=%q, want playwright-persistent-mcp / host", dec.BackendKind, dec.RunsOn)
	}
	for _, k := range dec.FallbackOrder {
		if k != ports.BrowserBackendPlaywrightPersistentMCP && k != ports.BrowserBackendChromeDevToolsMCP {
			t.Fatalf("local_only FallbackOrder leaked non-local backend %q: %v", k, dec.FallbackOrder)
		}
	}

	// Verify bot rule still beats org UNLOCKED rule (precedence step (b) > (c)).
	partnerDec, err := r.Resolve(ctx, ports.RouteRequest{
		BotID:      "bot-atlas",
		URL:        "https://portal.partner.acme.test/items",
		HostOnline: true,
	})
	if err != nil {
		t.Fatalf("Resolve(unlocked partner): %v", err)
	}
	if partnerDec.MatchedScope != router.ScopeBotRule || partnerDec.BackendKind != ports.BrowserBackendKernelMCP {
		t.Fatalf("expected bot rule to override unlocked org rule, got %+v", partnerDec)
	}
}

// TestAC2_OfflineHostRefusesCloudDowngradeForCorpAndRFC1918EvenWithOverride covers AC2:
// Given host `hugod` offline and a URL matching `*.corp.acme.test` or
// `http://10.0.4.12/admin` (plus .local, .internal, Tailscale CGNAT, and IPv6 ULA),
// when Resolve or Open runs even if a caller passes `fallback_cloud_stealth`,
// then the router strictly refuses cloud downgrade (`ErrHostOfflineLocalOnly` /
// `queue_and_notify` or `fail_host_offline`) and NEVER touches a cloud backend.
func TestAC2_OfflineHostRefusesCloudDowngradeForCorpAndRFC1918EvenWithOverride(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-acme")
	routing := browserfake.NewRoutingRepo()
	orgPol := ports.BrowserRoutingPolicy{
		ID:              "pol-org-acme",
		Mode:            ports.BrowserRoutingModeAuto,
		OfflineFallback: ports.BrowserOfflineFallbackCloudStealth,
		SnapshotFirst:   true,
		ScreenshotMode:  ports.BrowserScreenshotOnDemand,
	}
	if err := routing.PutOrgPolicy(ctx, orgPol, 0); err != nil {
		t.Fatalf("PutOrgPolicy: %v", err)
	}
	if err := routing.ReplaceRules(ctx, orgPol.ID, []ports.BrowserRoutingRule{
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
			ID:              "rule-fail-fast-local",
			Priority:        15,
			DomainPattern:   "*.strict-local.acme.test",
			Mode:            ports.BrowserRoutingModeLocalOnly,
			BackendOrder:    []ports.BrowserBackendKind{ports.BrowserBackendPlaywrightPersistentMCP},
			OfflineFallback: ports.BrowserOfflineFailHostOffline,
			Locked:          false,
		},
	}); err != nil {
		t.Fatalf("ReplaceRules: %v", err)
	}

	cloudBackend := &countingBackend{kind: ports.BrowserBackendBrowserbaseMCP}
	var sinkMu sync.Mutex
	var emitted []gen.HugoEvent

	r := router.New(router.Config{
		RoutingRepo: routing,
		Policy:      ports.AllowAllPolicy{},
		Backends: map[ports.BrowserBackendKind]ports.BrowserBackend{
			ports.BrowserBackendBrowserbaseMCP: cloudBackend,
		},
		EventSink: func(_ context.Context, _ gen.EventEnvelope, ev gen.HugoEvent) {
			sinkMu.Lock()
			emitted = append(emitted, ev)
			sinkMu.Unlock()
		},
	})

	cases := []struct {
		name           string
		url            string
		wantAction     ports.BrowserOfflineFallback
		callerOverride ports.BrowserOfflineFallback
	}{
		{
			name:           "corp_locked_with_caller_cloud_override",
			url:            "https://intranet.corp.acme.test/hr?token=supersecret",
			wantAction:     ports.BrowserOfflineQueueAndNotify,
			callerOverride: ports.BrowserOfflineFallbackCloudStealth,
		},
		{
			name:           "rfc1918_10_net_with_caller_cloud_override",
			url:            "http://10.0.4.12/admin?session=abc123",
			wantAction:     ports.BrowserOfflineQueueAndNotify,
			callerOverride: ports.BrowserOfflineFallbackCloudStealth,
		},
		{
			name:           "rfc1918_192_168",
			url:            "http://192.168.1.50:8080/router",
			wantAction:     ports.BrowserOfflineQueueAndNotify,
			callerOverride: ports.BrowserOfflineFallbackCloudStealth,
		},
		{
			name:           "dot_internal_hostname",
			url:            "https://jira.internal/issues",
			wantAction:     ports.BrowserOfflineQueueAndNotify,
			callerOverride: ports.BrowserOfflineFallbackCloudStealth,
		},
		{
			name:           "dot_local_hostname",
			url:            "http://printer.local/status",
			wantAction:     ports.BrowserOfflineQueueAndNotify,
			callerOverride: ports.BrowserOfflineFallbackCloudStealth,
		},
		{
			name:           "tailscale_cgnat_vpn_ip",
			url:            "http://100.88.12.5/internal",
			wantAction:     ports.BrowserOfflineQueueAndNotify,
			callerOverride: ports.BrowserOfflineFallbackCloudStealth,
		},
		{
			name:           "local_only_fail_host_offline_preserves_fail_fast",
			url:            "https://vault.strict-local.acme.test/",
			wantAction:     ports.BrowserOfflineFailHostOffline,
			callerOverride: ports.BrowserOfflineFallbackCloudStealth,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dec, err := r.ResolveWithOptions(ctx, ports.RouteRequest{
				BotID:      "bot-atlas",
				URL:        tc.url,
				HostOnline: false,
			}, router.ResolveOptions{
				OfflineFallbackOverride: tc.callerOverride,
			})
			if !errors.Is(err, ports.ErrHostOfflineLocalOnly) {
				t.Fatalf("ResolveWithOptions(%s) err = %v, want ErrHostOfflineLocalOnly", tc.url, err)
			}
			if dec.Tier != ports.BrowserTierLocalPortal || dec.Mode != ports.BrowserRoutingModeLocalOnly {
				t.Fatalf("ResolveWithOptions(%s) downgraded to tier=%q mode=%q", tc.url, dec.Tier, dec.Mode)
			}
			if dec.OfflineAction != tc.wantAction {
				t.Fatalf("OfflineAction = %q, want %q", dec.OfflineAction, tc.wantAction)
			}

			// Open must also refuse cloud downgrade and never touch cloudBackend.
			if _, openErr := r.Open(ctx, router.OpenRequest{
				Route: ports.RouteRequest{
					BotID:      "bot-atlas",
					URL:        tc.url,
					HostOnline: false,
				},
				OfflineFallbackOverride: tc.callerOverride,
			}); !errors.Is(openErr, ports.ErrHostOfflineLocalOnly) {
				t.Fatalf("Open(%s) err = %v, want ErrHostOfflineLocalOnly", tc.url, openErr)
			}

			// Preview must report the same offline action without returning an error.
			previewDec, previewErr := r.PreviewWithOptions(ctx, ports.RouteRequest{
				BotID:      "bot-atlas",
				URL:        tc.url,
				HostOnline: false,
			}, router.ResolveOptions{
				OfflineFallbackOverride: tc.callerOverride,
			})
			if previewErr != nil {
				t.Fatalf("PreviewWithOptions(%s) err = %v, want nil", tc.url, previewErr)
			}
			if previewDec.OfflineAction != tc.wantAction || previewDec.Mode != ports.BrowserRoutingModeLocalOnly {
				t.Fatalf("PreviewWithOptions(%s) = %+v, want local_only + %q", tc.url, previewDec, tc.wantAction)
			}
		})
	}

	if cloudBackend.opens() != 0 {
		t.Fatalf("cloud backend was opened %d times for offline local_only/VPN URLs, want 0", cloudBackend.opens())
	}

	// Verify emitted failover events never leaked URL query secrets.
	sinkMu.Lock()
	defer sinkMu.Unlock()
	if len(emitted) == 0 {
		t.Fatal("expected browser.backend.failover events for offline local_only routes")
	}
	for _, ev := range emitted {
		fo, ok := ev.(gen.BrowserBackendFailoverEvent)
		if !ok {
			continue
		}
		if strings.Contains(fo.SiteOrigin, "supersecret") || strings.Contains(fo.SiteOrigin, "abc123") || strings.Contains(fo.SiteOrigin, "?") {
			t.Fatalf("failover event leaked query string in site_origin: %q", fo.SiteOrigin)
		}
	}

	// Verify non-private, non-local_only Tier 2 route with fallback_cloud_stealth
	// CAN transition to Tier 3 cloud stealth when paired host is offline.
	nonPrivateDec, err := r.Resolve(ctx, ports.RouteRequest{
		BotID:      "bot-atlas",
		URL:        "https://public-portal.example.com/orders",
		RunOrigin:  "portal",
		HostOnline: false,
	})
	if err != nil {
		t.Fatalf("Resolve(non-private auto portal offline with fallback_cloud_stealth): %v", err)
	}
	if nonPrivateDec.Tier != ports.BrowserTierCloudStealth || nonPrivateDec.OfflineAction != ports.BrowserOfflineFallbackCloudStealth {
		t.Fatalf("expected non-private fallback_cloud_stealth to promote to Tier 3, got %+v", nonPrivateDec)
	}
}

// TestAC3_StrictPartnerFailoverOn429AndTimeoutEmitsFailoverEvent covers AC3:
// Given `*.strict-partner.test` with `backend_order: ['browserbase-mcp', 'kernel-mcp']`
// and `/fake/browser-mcp/browserbase?fault=429` (plus `?fault=timeout`),
// when Open runs, then the router fails over automatically to `kernel-mcp`,
// emits `browser.backend.failover`, `browser.backend.health`, and
// `browser.route.selected`, records `hugo.browser.route_decisions` with zero ID
// attributes, and scrubs secrets/query tokens from logs and events.
func TestAC3_StrictPartnerFailoverOn429AndTimeoutEmitsFailoverEvent(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-acme")
	srv := httptest.NewServer(browsermcp.NewHandler())
	t.Cleanup(srv.Close)

	const bbAPIKey = "bb_live_secret_failover_998877"
	const kernelAPIKey = "kn_live_secret_failover_112233"
	const querySecret = "TOP_SECRET_QUERY_TOKEN_XYZ"

	secrets := corefakes.NewMemorySecrets(map[string]string{
		cloudmcp.DefaultBrowserbaseAPIKeySecretRef:    bbAPIKey,
		cloudmcp.DefaultBrowserbaseProjectIDSecretRef: "proj_acme_01",
		cloudmcp.DefaultKernelAPIKeySecretRef:         kernelAPIKey,
	})

	routing := browserfake.NewRoutingRepo()
	orgPol := ports.BrowserRoutingPolicy{
		ID:              "pol-org-acme",
		Mode:            ports.BrowserRoutingModeAuto,
		OfflineFallback: ports.BrowserOfflineQueueAndNotify,
		SnapshotFirst:   true,
		ScreenshotMode:  ports.BrowserScreenshotOnDemand,
	}
	if err := routing.PutOrgPolicy(ctx, orgPol, 0); err != nil {
		t.Fatalf("PutOrgPolicy: %v", err)
	}
	if err := routing.ReplaceRules(ctx, orgPol.ID, []ports.BrowserRoutingRule{
		{
			ID:              "rule-strict-partner",
			Priority:        10,
			DomainPattern:   "*.strict-partner.test",
			Mode:            ports.BrowserRoutingModeCloudStealth,
			BackendOrder:    []ports.BrowserBackendKind{ports.BrowserBackendBrowserbaseMCP, ports.BrowserBackendKernelMCP},
			OfflineFallback: ports.BrowserOfflineFallbackCloudStealth,
			StickyProxy:     true,
			ProxyCountry:    "US",
		},
	}); err != nil {
		t.Fatalf("ReplaceRules: %v", err)
	}

	bb429, err := cloudmcp.New(cloudmcp.Config{
		Kind:                  ports.BrowserBackendBrowserbaseMCP,
		EndpointURL:           srv.URL + "/fake/browser-mcp/browserbase?auth=apikey&fault=429",
		CredentialSource:      ports.BrowserCredentialPlatformSecret,
		Secrets:               secrets,
		AllowPrivateEndpoints: true,
	})
	if err != nil {
		t.Fatalf("cloudmcp.New(browserbase 429): %v", err)
	}
	t.Cleanup(func() { _ = bb429.Close() })

	kernelOK, err := cloudmcp.New(cloudmcp.Config{
		Kind:                  ports.BrowserBackendKernelMCP,
		EndpointURL:           srv.URL + "/fake/browser-mcp/kernel?auth=apikey",
		CredentialSource:      ports.BrowserCredentialPlatformSecret,
		Secrets:               secrets,
		AllowPrivateEndpoints: true,
	})
	if err != nil {
		t.Fatalf("cloudmcp.New(kernel ok): %v", err)
	}
	t.Cleanup(func() { _ = kernelOK.Close() })

	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
	bus := corefakes.NewMemoryBus(clk)
	failoverSub, err := bus.Subscribe(ctx, router.EventTopicBackendFailover)
	if err != nil {
		t.Fatalf("Subscribe(failover): %v", err)
	}
	defer func() { _ = failoverSub.Unsubscribe() }()

	selectedSub, err := bus.Subscribe(ctx, router.EventTopicRouteSelected)
	if err != nil {
		t.Fatalf("Subscribe(selected): %v", err)
	}
	defer func() { _ = selectedSub.Unsubscribe() }()

	healthSub, err := bus.Subscribe(ctx, router.EventTopicBackendHealth)
	if err != nil {
		t.Fatalf("Subscribe(health): %v", err)
	}
	defer func() { _ = healthSub.Unsubscribe() }()

	reader, mp := newTestMeter(t)
	spanExp, tp := newTestTracer(t)
	var logBuf bytes.Buffer

	r := router.New(router.Config{
		RoutingRepo: routing,
		Backends: map[ports.BrowserBackendKind]ports.BrowserBackend{
			ports.BrowserBackendBrowserbaseMCP: bb429,
			ports.BrowserBackendKernelMCP:      kernelOK,
		},
		Policy: ports.AllowAllPolicy{},
		Bus:    bus,
		Clock:  clk,
		Logger: newTestLogger(&logBuf),
		Meter:  mp.Meter(telemetry.InstrumentationName),
		Tracer: tp.Tracer("browser-router-test"),
	})

	res, err := r.Open(ctx, router.OpenRequest{
		Route: ports.RouteRequest{
			BotID:      "bot-atlas",
			URL:        "https://app.strict-partner.test/orders?api_token=" + querySecret,
			HostOnline: true,
		},
		Open: ports.BrowserOpenRequest{
			RunID: "run-ac3-01",
		},
		ConversationID: "conv-ac3-01",
		Fence:          7,
	})
	if err != nil {
		t.Fatalf("Open(strict-partner with 429 primary): %v", err)
	}
	defer func() { _ = res.Session.Close() }()

	if res.Decision.BackendKind != ports.BrowserBackendKernelMCP {
		t.Fatalf("final BackendKind = %q, want kernel-mcp", res.Decision.BackendKind)
	}
	if res.Session.BackendKind() != ports.BrowserBackendKernelMCP {
		t.Fatalf("session BackendKind = %q, want kernel-mcp", res.Session.BackendKind())
	}
	if len(res.Attempts) != 1 || res.Attempts[0].BackendKind != ports.BrowserBackendBrowserbaseMCP || res.Attempts[0].Reason != "rate_limited" {
		t.Fatalf("unexpected failover attempts: %+v", res.Attempts)
	}

	// Verify live session works after failover.
	page, err := res.Session.Navigate(ctx, "https://app.strict-partner.test/orders", ports.BrowserNavigateOpts{})
	if err != nil {
		t.Fatalf("Navigate on failover kernel-mcp session: %v", err)
	}
	if !strings.Contains(page.URL, "strict-partner.test") {
		t.Fatalf("unexpected navigated URL: %q", page.URL)
	}

	// Verify AsyncAPI browser.backend.failover event on ports.Bus.
	failoverMsg := readBusEvent(t, failoverSub)
	envFO, evFO, err := gen.DecodeEventEnvelope(failoverMsg)
	if err != nil {
		t.Fatalf("DecodeEventEnvelope(failover): %v", err)
	}
	fo, ok := evFO.(*gen.BrowserBackendFailoverEvent)
	if !ok {
		t.Fatalf("failover event type = %T, want *gen.BrowserBackendFailoverEvent", evFO)
	}
	if envFO.AccountID != "acct-acme" || envFO.BotID != "bot-atlas" || envFO.RunID != "run-ac3-01" || envFO.Fence != 7 {
		t.Fatalf("unexpected failover envelope: %+v", envFO)
	}
	if fo.FromBackend != string(ports.BrowserBackendBrowserbaseMCP) ||
		fo.ToBackend != string(ports.BrowserBackendKernelMCP) ||
		fo.Reason != "rate_limited" ||
		fo.SiteOrigin != "https://app.strict-partner.test" {
		t.Fatalf("unexpected failover payload: %+v", fo)
	}

	// Verify AsyncAPI browser.route.selected event on ports.Bus.
	selMsg := readBusEvent(t, selectedSub)
	_, evSel, err := gen.DecodeEventEnvelope(selMsg)
	if err != nil {
		t.Fatalf("DecodeEventEnvelope(selected): %v", err)
	}
	sel, ok := evSel.(*gen.BrowserRouteSelectedEvent)
	if !ok {
		t.Fatalf("selected event type = %T, want *gen.BrowserRouteSelectedEvent", evSel)
	}
	if sel.BackendKind != string(ports.BrowserBackendKernelMCP) ||
		sel.Tier != string(ports.BrowserTierCloudStealth) ||
		sel.RoutingMode != string(ports.BrowserRoutingModeCloudStealth) ||
		sel.RuleID != "rule-strict-partner" ||
		sel.SiteOrigin != "https://app.strict-partner.test" {
		t.Fatalf("unexpected route.selected payload: %+v", sel)
	}

	// Verify AsyncAPI browser.backend.health transition event for degraded browserbase-mcp.
	healthMsg := readBusEvent(t, healthSub)
	_, evHealth, err := gen.DecodeEventEnvelope(healthMsg)
	if err != nil {
		t.Fatalf("DecodeEventEnvelope(health): %v", err)
	}
	bh, ok := evHealth.(*gen.BrowserBackendHealthEvent)
	if !ok {
		t.Fatalf("health event type = %T, want *gen.BrowserBackendHealthEvent", evHealth)
	}
	if bh.BackendKind != string(ports.BrowserBackendBrowserbaseMCP) || bh.Health != string(ports.BrowserHealthDegraded) {
		t.Fatalf("unexpected health transition payload: %+v", bh)
	}

	// While browserbase-mcp is in cooldown, subsequent Resolve prefers healthy kernel-mcp first!
	nextDec, err := r.Resolve(ctx, ports.RouteRequest{
		BotID:      "bot-atlas",
		URL:        "https://app.strict-partner.test/orders",
		HostOnline: true,
	})
	if err != nil {
		t.Fatalf("Resolve(during cooldown): %v", err)
	}
	if nextDec.BackendKind != ports.BrowserBackendKernelMCP {
		t.Fatalf("expected cooldown health-aware ordering to pick kernel-mcp first, got %+v", nextDec)
	}

	// Verify OTel hugo.browser.route_decisions counter emitted with ZERO entity IDs.
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("reader.Collect: %v", err)
	}
	foundRouteMetric := false
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != telemetry.MetricBrowserRouteDecisions {
				continue
			}
			foundRouteMetric = true
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("hugo.browser.route_decisions data = %T, want Sum[int64]", m.Data)
			}
			for _, dp := range sum.DataPoints {
				for _, kv := range dp.Attributes.ToSlice() {
					k := string(kv.Key)
					if telemetry.IsForbiddenMetricAttrKey(k) {
						t.Fatalf("hugo.browser.route_decisions leaked forbidden ID attr %q", k)
					}
					if k != "tier" && k != "backend_kind" && k != "outcome" {
						t.Fatalf("hugo.browser.route_decisions has unexpected attr %q", k)
					}
				}
			}
		}
	}
	if !foundRouteMetric {
		t.Fatalf("expected OTel metric %q to be recorded", telemetry.MetricBrowserRouteDecisions)
	}

	// Verify OTel spans emitted.
	if spans := spanExp.GetSpans(); len(spans) == 0 {
		t.Fatal("expected OTel router spans to be recorded")
	}

	// Verify structured logs & bus payloads never leak API keys or URL query secrets.
	logs := logBuf.String()
	if !strings.Contains(logs, router.LogEvent) {
		t.Fatalf("expected structured log %q in logs:\n%s", router.LogEvent, logs)
	}
	for _, leak := range []string{bbAPIKey, kernelAPIKey, querySecret} {
		if strings.Contains(logs, leak) {
			t.Fatalf("structured logs leaked secret %q:\n%s", leak, logs)
		}
		if strings.Contains(string(failoverMsg), leak) || strings.Contains(string(selMsg), leak) {
			t.Fatalf("AsyncAPI event payload leaked secret %q", leak)
		}
	}

	// Also verify timeout failover (?fault=timeout -> kernel-mcp).
	t.Run("timeout_failover", func(t *testing.T) {
		bbTimeout, err := cloudmcp.New(cloudmcp.Config{
			Kind:                  ports.BrowserBackendBrowserbaseMCP,
			EndpointURL:           srv.URL + "/fake/browser-mcp/browserbase?auth=apikey&fault=timeout",
			CredentialSource:      ports.BrowserCredentialPlatformSecret,
			Secrets:               secrets,
			RequestTimeout:        120 * time.Millisecond,
			AllowPrivateEndpoints: true,
		})
		if err != nil {
			t.Fatalf("cloudmcp.New(timeout): %v", err)
		}
		defer func() { _ = bbTimeout.Close() }()

		var gotFailover *gen.BrowserBackendFailoverEvent
		tr := router.New(router.Config{
			RoutingRepo: routing,
			Policy:      ports.AllowAllPolicy{},
			Backends: map[ports.BrowserBackendKind]ports.BrowserBackend{
				ports.BrowserBackendBrowserbaseMCP: bbTimeout,
				ports.BrowserBackendKernelMCP:      kernelOK,
			},
			EventSink: func(_ context.Context, _ gen.EventEnvelope, ev gen.HugoEvent) {
				if fo, ok := ev.(gen.BrowserBackendFailoverEvent); ok {
					cp := fo
					gotFailover = &cp
				}
			},
		})
		out, err := tr.Open(ctx, router.OpenRequest{
			Route: ports.RouteRequest{
				BotID:      "bot-atlas",
				URL:        "https://app.strict-partner.test/reports",
				HostOnline: true,
			},
		})
		if err != nil {
			t.Fatalf("Open(timeout primary): %v", err)
		}
		defer func() { _ = out.Session.Close() }()

		if out.Decision.BackendKind != ports.BrowserBackendKernelMCP {
			t.Fatalf("timeout failover BackendKind = %q, want kernel-mcp", out.Decision.BackendKind)
		}
		if gotFailover == nil || gotFailover.Reason != "timeout" {
			t.Fatalf("expected timeout failover event, got %+v", gotFailover)
		}
	})
}

// TestAC4_AutoModePublicResearchSelectsTier1PlaywrightStateless covers AC4:
// Given `mode: auto` on a public research URL, when Resolve runs, then it
// selects Tier 1 `playwright-mcp` stateless with `snapshot_first: true` and
// `screenshot_mode: on_demand`. Also verifies BROWSER_DEFAULT_MODE fallback and
// sensitive-site blocking.
func TestAC4_AutoModePublicResearchSelectsTier1PlaywrightStateless(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-acme")
	r := router.New(router.Config{})

	dec, err := r.Resolve(ctx, ports.RouteRequest{
		BotID:      "bot-atlas",
		URL:        "https://docs.golang.org/pkg/net/http/",
		RunOrigin:  "chat",
		HostOnline: true,
	})
	if err != nil {
		t.Fatalf("Resolve(public research URL): %v", err)
	}
	if dec.Tier != ports.BrowserTierStateless || dec.Mode != ports.BrowserRoutingModeAuto {
		t.Fatalf("got tier=%q mode=%q, want tier1_stateless / auto", dec.Tier, dec.Mode)
	}
	if dec.BackendKind != ports.BrowserBackendPlaywrightMCP {
		t.Fatalf("got backend=%q, want playwright-mcp", dec.BackendKind)
	}
	if !dec.SnapshotFirst || dec.ScreenshotMode != ports.BrowserScreenshotOnDemand {
		t.Fatalf("got snapshot_first=%v screenshot_mode=%q, want true / on_demand", dec.SnapshotFirst, dec.ScreenshotMode)
	}

	// Verify BROWSER_DEFAULT_MODE env fallback when no org/bot policy is stored.
	rEnv := router.New(router.Config{
		EnvLookup: func(key string) string {
			if key == router.EnvDefaultMode {
				return string(ports.BrowserRoutingModeCloudStealth)
			}
			return ""
		},
	})
	envDec, err := rEnv.Resolve(ctx, ports.RouteRequest{
		URL:        "https://research.example.com/article",
		HostOnline: true,
	})
	if err != nil {
		t.Fatalf("Resolve(BROWSER_DEFAULT_MODE=cloud_stealth): %v", err)
	}
	if envDec.Mode != ports.BrowserRoutingModeCloudStealth || envDec.Tier != ports.BrowserTierCloudStealth {
		t.Fatalf("expected BROWSER_DEFAULT_MODE=cloud_stealth to apply, got %+v", envDec)
	}

	// Sensitive sites MUST be blocked unconditionally even under mode: auto.
	for _, blockedURL := range []string{
		"https://www.chase.com/personal",
		"https://my.1password.com/vault",
		"chrome://settings/passwords",
		"file:///etc/passwd",
	} {
		if _, err := r.Resolve(ctx, ports.RouteRequest{
			URL:        blockedURL,
			HostOnline: true,
		}); !errors.Is(err, ports.ErrSiteBlocked) {
			t.Fatalf("Resolve(%q) err = %v, want ErrSiteBlocked", blockedURL, err)
		}
	}
}

// TestAC5_PolicyAuditFirstGateHealthProbeAndWireLifecycle covers AC5 & NFRs:
// - POL-ENGINE audit-first gate blocks Open before touching any backend
// - ProbeHealth emits browser.backend.health only on transitions
// - Wire (hugod SQLite) and WireCloud (hugo-cloud) attach cleanly without leaking resources
func TestAC5_PolicyAuditFirstGateHealthProbeAndWireLifecycle(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-acme")

	t.Run("nil_policy_fails_closed_before_dispatch", func(t *testing.T) {
		backend := &countingBackend{kind: ports.BrowserBackendPlaywrightMCP}
		reader, mp := newTestMeter(t)
		var logBuf bytes.Buffer
		rNoPol := router.New(router.Config{
			Backends: map[ports.BrowserBackendKind]ports.BrowserBackend{
				ports.BrowserBackendPlaywrightMCP: backend,
			},
			Logger: newTestLogger(&logBuf),
			Meter:  mp.Meter(telemetry.InstrumentationName),
		})

		_, err := rNoPol.Open(ctx, router.OpenRequest{
			Route: ports.RouteRequest{
				BotID:      "bot-atlas",
				URL:        "https://docs.example.com",
				HostOnline: true,
			},
		})
		if !errors.Is(err, router.ErrPolicyUnavailable) || !errors.Is(err, router.ErrPolicyDenied) {
			t.Fatalf("Open(nil policy) err = %v, want ErrPolicyUnavailable wrapping ErrPolicyDenied", err)
		}
		if backend.opens() != 0 {
			t.Fatalf("backend opened %d times with nil policy, want 0 (fail closed)", backend.opens())
		}
		if !strings.Contains(logBuf.String(), `"outcome":"policy_unavailable"`) {
			t.Fatalf("expected policy_unavailable structured log, got:\n%s", logBuf.String())
		}

		var rm metricdata.ResourceMetrics
		if err := reader.Collect(ctx, &rm); err != nil {
			t.Fatalf("reader.Collect: %v", err)
		}
		sawUnavailable := false
		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				if m.Name != telemetry.MetricBrowserRouteDecisions {
					continue
				}
				if sum, ok := m.Data.(metricdata.Sum[int64]); ok {
					for _, dp := range sum.DataPoints {
						for _, kv := range dp.Attributes.ToSlice() {
							if kv.Key == "outcome" && kv.Value.AsString() == "policy_unavailable" {
								sawUnavailable = true
							}
						}
					}
				}
			}
		}
		if !sawUnavailable {
			t.Fatal("expected hugo.browser.route_decisions counter with outcome=policy_unavailable")
		}
	})

	t.Run("policy_engine_audit_first_blocks_open_before_dispatch", func(t *testing.T) {
		auditRec := &recordingAuditWriter{}
		pol := engine.New(engine.WithAuditWriter(auditRec))
		scriptedDeny := ports.NewScriptedPolicy(ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeDeny,
			RuleID:  "org-deny-browser",
			Reason:  "blocked by org browser policy",
			Step:    "rule",
		})

		backend := &countingBackend{kind: ports.BrowserBackendPlaywrightMCP}
		rDeny := router.New(router.Config{
			Backends: map[ports.BrowserBackendKind]ports.BrowserBackend{
				ports.BrowserBackendPlaywrightMCP: backend,
			},
			Policy: scriptedDeny,
		})
		_, err := rDeny.Open(ctx, router.OpenRequest{
			Route: ports.RouteRequest{
				BotID:      "bot-atlas",
				URL:        "https://docs.example.com",
				HostOnline: true,
			},
		})
		if !errors.Is(err, router.ErrPolicyDenied) {
			t.Fatalf("Open(policy deny) err = %v, want ErrPolicyDenied", err)
		}
		if backend.opens() != 0 {
			t.Fatalf("backend opened %d times despite policy deny, want 0", backend.opens())
		}

		// Real POL-ENGINE allow path writes audit row BEFORE backend dispatch.
		rAllow := router.New(router.Config{
			Backends: map[ports.BrowserBackendKind]ports.BrowserBackend{
				ports.BrowserBackendPlaywrightMCP: backend,
			},
			Policy: pol,
		})
		res, err := rAllow.Open(ctx, router.OpenRequest{
			Route: ports.RouteRequest{
				BotID:      "bot-atlas",
				URL:        "https://docs.example.com",
				HostOnline: true,
			},
		})
		if err != nil {
			t.Fatalf("Open(POL-ENGINE allow): %v", err)
		}
		_ = res.Session.Close()
		if auditRec.count != 1 {
			t.Fatalf("POL-ENGINE auditCount = %d, want 1", auditRec.count)
		}
		if backend.opens() != 1 {
			t.Fatalf("backend opens = %d, want 1", backend.opens())
		}
	})

	t.Run("probe_health_emits_only_on_state_transition", func(t *testing.T) {
		var transitions []gen.BrowserBackendHealthEvent
		probeable := &countingBackend{
			kind:   ports.BrowserBackendKernelMCP,
			health: ports.BrowserBackendHealth{Kind: ports.BrowserBackendKernelMCP, State: ports.BrowserHealthHealthy},
		}
		r := router.New(router.Config{
			Backends: map[ports.BrowserBackendKind]ports.BrowserBackend{
				ports.BrowserBackendKernelMCP: probeable,
			},
			EventSink: func(_ context.Context, _ gen.EventEnvelope, ev gen.HugoEvent) {
				if h, ok := ev.(gen.BrowserBackendHealthEvent); ok {
					transitions = append(transitions, h)
				}
			},
		})

		// First probe: unknown -> healthy (emits).
		if _, err := r.ProbeHealth(ctx, "be-kernel-1", probeable); err != nil {
			t.Fatalf("ProbeHealth(1): %v", err)
		}
		// Second probe: healthy -> healthy (no duplicate emission).
		if _, err := r.ProbeHealth(ctx, "be-kernel-1", probeable); err != nil {
			t.Fatalf("ProbeHealth(2): %v", err)
		}
		// Third probe: healthy -> degraded (emits).
		probeable.health.State = ports.BrowserHealthDegraded
		if _, err := r.ProbeHealth(ctx, "be-kernel-1", probeable); err != nil {
			t.Fatalf("ProbeHealth(3): %v", err)
		}

		if len(transitions) != 2 {
			t.Fatalf("expected 2 health transition events, got %d: %+v", len(transitions), transitions)
		}
		if transitions[0].PreviousHealth != string(ports.BrowserHealthUnknown) || transitions[0].Health != string(ports.BrowserHealthHealthy) {
			t.Fatalf("unexpected first transition: %+v", transitions[0])
		}
		if transitions[1].PreviousHealth != string(ports.BrowserHealthHealthy) || transitions[1].Health != string(ports.BrowserHealthDegraded) {
			t.Fatalf("unexpected second transition: %+v", transitions[1])
		}
	})

	t.Run("multi_tenant_health_isolation", func(t *testing.T) {
		clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 16, 0, 0, 0, time.UTC))
		routing := browserfake.NewRoutingRepo()
		ctxA := ports.WithAccount(context.Background(), "acct-acme")
		ctxB := ports.WithAccount(context.Background(), "acct-globex")

		for _, tc := range []struct {
			ctx context.Context
			id  string
		}{
			{ctxA, "pol-a"},
			{ctxB, "pol-b"},
		} {
			if err := routing.PutOrgPolicy(tc.ctx, ports.BrowserRoutingPolicy{
				ID:              tc.id,
				Mode:            ports.BrowserRoutingModeCloudStealth,
				BackendOrder:    []ports.BrowserBackendKind{ports.BrowserBackendBrowserbaseMCP, ports.BrowserBackendKernelMCP},
				OfflineFallback: ports.BrowserOfflineFallbackCloudStealth,
				SnapshotFirst:   true,
				ScreenshotMode:  ports.BrowserScreenshotOnDemand,
			}, 0); err != nil {
				t.Fatalf("PutOrgPolicy(%s): %v", tc.id, err)
			}
		}

		r := router.New(router.Config{
			RoutingRepo: routing,
			Clock:       clk,
		})
		// Degrade browserbase-mcp strictly for tenant A.
		r.SetBackendHealth(ctxA, "", ports.BrowserBackendBrowserbaseMCP, ports.BrowserBackendHealth{
			Kind:  ports.BrowserBackendBrowserbaseMCP,
			State: ports.BrowserHealthDegraded,
		})
		// Simulate cooldown entry via ProbeHealth error on tenant A.
		_, _ = r.ProbeHealth(ctxA, "", &failingHealthBackend{kind: ports.BrowserBackendBrowserbaseMCP})

		decA, err := r.Resolve(ctxA, ports.RouteRequest{URL: "https://partner.example.com", HostOnline: true})
		if err != nil {
			t.Fatalf("Resolve(tenant A): %v", err)
		}
		if decA.BackendKind != ports.BrowserBackendKernelMCP {
			t.Fatalf("tenant A should deprioritize its degraded browserbase-mcp to kernel-mcp, got %+v", decA)
		}

		// Tenant B MUST still resolve browserbase-mcp first (zero cross-tenant health bleed).
		decB, err := r.Resolve(ctxB, ports.RouteRequest{URL: "https://partner.example.com", HostOnline: true})
		if err != nil {
			t.Fatalf("Resolve(tenant B): %v", err)
		}
		if decB.BackendKind != ports.BrowserBackendBrowserbaseMCP {
			t.Fatalf("tenant B was polluted by tenant A failure: got %+v, want browserbase-mcp", decB)
		}
	})

	t.Run("wire_hugod_and_wire_cloud_lifecycle", func(t *testing.T) {
		// Wire(hugod) without an attached policy MUST fail closed (skip registration + warn).
		var botWarnBuf bytes.Buffer
		bAppNoPol, err := botapp.New(ctx, botapp.Config{
			DataDir:          t.TempDir(),
			SQLiteDSN:        filepath.Join(t.TempDir(), "hugod-nopol.db"),
			DisableTelemetry: true,
			InstallToken:     "test-token",
			Logger:           newTestLogger(&botWarnBuf),
			Registrars:       []func(*botapp.App) error{router.Wire},
		})
		if err != nil {
			t.Fatalf("botapp.New(no policy) with router.Wire: %v", err)
		}
		if router.FromApp(bAppNoPol) != nil {
			t.Fatal("expected router.FromApp == nil when no Policy is attached to hugod App")
		}
		if !strings.Contains(botWarnBuf.String(), "wire_skipped_missing_policy") {
			t.Fatalf("expected wire_skipped_missing_policy warn log, got:\n%s", botWarnBuf.String())
		}
		if err := bAppNoPol.Close(ctx); err != nil {
			t.Fatalf("botapp(no policy).Close: %v", err)
		}

		// WireWithPolicy(hugod) with a real policy registers cleanly and cleans up on Close.
		bApp, err := botapp.New(ctx, botapp.Config{
			DataDir:          t.TempDir(),
			SQLiteDSN:        filepath.Join(t.TempDir(), "hugod.db"),
			DisableTelemetry: true,
			InstallToken:     "test-token",
			Registrars: []func(*botapp.App) error{
				func(a *botapp.App) error {
					router.SetBotPolicy(a, ports.AllowAllPolicy{})
					return router.Wire(a)
				},
			},
		})
		if err != nil {
			t.Fatalf("botapp.New with router.Wire + policy: %v", err)
		}
		r := router.FromApp(bApp)
		if r == nil {
			t.Fatal("router.FromApp(bApp) = nil, want wired Router")
		}
		if _, err := r.Resolve(ctx, ports.RouteRequest{
			URL:        "https://docs.example.com",
			HostOnline: true,
		}); err != nil {
			t.Fatalf("wired hugod router.Resolve: %v", err)
		}
		if err := bApp.Close(ctx); err != nil {
			t.Fatalf("botapp.Close: %v", err)
		}
		if router.FromApp(bApp) != nil {
			t.Fatal("expected router.FromApp(bApp) == nil after Close")
		}

		// WireCloud without a.Policy MUST fail closed (skip registration + warn).
		var cloudWarnBuf bytes.Buffer
		cAppNoPol, err := cloudapp.New(ctx, cloudapp.Config{
			Role: cloudapp.RoleAPI,
		}, cloudapp.WithRegistrations(func(a *cloudapp.App) {
			a.Logger = newTestLogger(&cloudWarnBuf)
			router.WireCloud(a)
		}))
		if err != nil {
			t.Fatalf("cloudapp.New(no policy) with router.WireCloud: %v", err)
		}
		if router.ForCloudApp(cAppNoPol) != nil {
			t.Fatal("expected router.ForCloudApp == nil when a.Policy == nil")
		}
		if _, ok := cAppNoPol.Repos.Lookup(router.RepoNameBrowserRouter); ok {
			t.Fatal("expected browser_router NOT registered when a.Policy == nil")
		}
		if !strings.Contains(cloudWarnBuf.String(), "wire_skipped_missing_policy") {
			t.Fatalf("expected wire_skipped_missing_policy warn log for cloud, got:\n%s", cloudWarnBuf.String())
		}
		if err := cAppNoPol.Close(ctx); err != nil {
			t.Fatalf("cloudapp(no policy).Close: %v", err)
		}

		// WireCloud with a.Policy != nil registers cleanly and cleans up on Close.
		cApp, err := cloudapp.New(ctx, cloudapp.Config{
			Role: cloudapp.RoleAPI,
		}, cloudapp.WithRegistrations(func(a *cloudapp.App) {
			a.Policy = ports.AllowAllPolicy{}
			router.WireCloud(a)
		}))
		if err != nil {
			t.Fatalf("cloudapp.New with router.WireCloud + policy: %v", err)
		}
		if router.ForCloudApp(cApp) == nil {
			t.Fatal("router.ForCloudApp(cApp) = nil, want wired Router")
		}
		if _, ok := cApp.Repos.Lookup(router.RepoNameBrowserRouter); !ok {
			t.Fatal("expected browser_router registered in cloud App.Repos")
		}
		if err := cApp.Close(ctx); err != nil {
			t.Fatalf("cloudapp.Close: %v", err)
		}
		if router.ForCloudApp(cApp) != nil {
			t.Fatal("expected router.ForCloudApp(cApp) == nil after Close")
		}
	})
}

func TestMatcher_CIDRAndOriginSanitization(t *testing.T) {
	if got := router.SanitizeSiteOrigin("https://user:pass@App.Example.COM:8443/path?token=secret#frag"); got != "https://app.example.com:8443" {
		t.Fatalf("SanitizeSiteOrigin = %q, want https://app.example.com:8443", got)
	}
	if !router.MatchDomainPattern("10.0.0.0/8", "http://10.24.5.9/admin") {
		t.Fatal("expected CIDR 10.0.0.0/8 to match 10.24.5.9")
	}
	if router.MatchDomainPattern("10.0.0.0/8", "https://example.com") {
		t.Fatal("expected CIDR 10.0.0.0/8 not to match public hostname")
	}
	if !router.IsPrivateLocalOrVPNPattern("10.0.0.0/8") || !router.IsPrivateLocalOrVPNPattern("*.vpn.acme.test") {
		t.Fatal("expected CIDR and *.vpn.* patterns to be classified private/VPN")
	}
	if !router.MatchDomainPattern("app.acme.test/admin/*", "https://app.acme.test/admin/users") {
		t.Fatal("expected path prefix pattern to match")
	}
	if router.MatchDomainPattern("app.acme.test/admin/*", "https://app.acme.test/public") {
		t.Fatal("expected path prefix pattern not to match /public")
	}
	_ = attribute.String("k", "v")
}

func readBusEvent(t *testing.T, sub ports.Subscription) []byte {
	t.Helper()
	select {
	case msg := <-sub.Messages():
		return msg.Payload
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for AsyncAPI event on ports.Bus")
		return nil
	}
}

type recordingAuditWriter struct {
	mu    sync.Mutex
	count int
}

func (w *recordingAuditWriter) RecordDecision(_ context.Context, _ ports.PolicyRequest, _ ports.PolicyDecision) error {
	w.mu.Lock()
	w.count++
	w.mu.Unlock()
	return nil
}

type countingBackend struct {
	mu     sync.Mutex
	kind   ports.BrowserBackendKind
	health ports.BrowserBackendHealth
	count  int
}

func (b *countingBackend) Kind() ports.BrowserBackendKind { return b.kind }
func (b *countingBackend) Capabilities() ports.BrowserBackendCapabilities {
	return ports.BrowserBackendCapabilities{Kind: b.kind, Tier: b.kind.DefaultTier()}
}
func (b *countingBackend) Open(_ context.Context, req ports.BrowserOpenRequest) (ports.BrowserSession, error) {
	b.mu.Lock()
	b.count++
	b.mu.Unlock()
	fb := browserfake.NewBackend(b.kind)
	return fb.Open(context.Background(), req)
}
func (b *countingBackend) Health(_ context.Context) (ports.BrowserBackendHealth, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.health.State == "" {
		return ports.BrowserBackendHealth{Kind: b.kind, State: ports.BrowserHealthHealthy}, nil
	}
	return b.health, nil
}
func (b *countingBackend) Close() error { return nil }
func (b *countingBackend) opens() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.count
}

type failingHealthBackend struct {
	kind ports.BrowserBackendKind
}

func (b *failingHealthBackend) Kind() ports.BrowserBackendKind { return b.kind }
func (b *failingHealthBackend) Capabilities() ports.BrowserBackendCapabilities {
	return ports.BrowserBackendCapabilities{Kind: b.kind, Tier: b.kind.DefaultTier()}
}
func (b *failingHealthBackend) Open(_ context.Context, _ ports.BrowserOpenRequest) (ports.BrowserSession, error) {
	return nil, ports.ErrBackendUnavailable
}
func (b *failingHealthBackend) Health(_ context.Context) (ports.BrowserBackendHealth, error) {
	return ports.BrowserBackendHealth{Kind: b.kind, State: ports.BrowserHealthDegraded}, ports.ErrBackendUnavailable
}
func (b *failingHealthBackend) Close() error { return nil }

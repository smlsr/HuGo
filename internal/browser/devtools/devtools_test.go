package devtools_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/cmd/hugo-fakes/browsermcp"
	"github.com/hugo-ai/hugo/internal/browser/devtools"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/browser/conformance"
)

const (
	fakeAllowlistedTabID = "tab-portal-allowlisted"
	fakePersonalTabID    = "tab-personal-unconsented"
	fakeBankingTabID     = "tab-banking-sensitive"

	fakeAllowlistedOrigin = "https://portal.corp.acme.test"
	fakePersonalTitle     = "Personal Inbox — Private Mail"
	fakePersonalURL       = "https://mail.personal.example.test/inbox"
	fakeBankingTitle      = "First National Bank — Account Summary"
	fakeBankingURL        = "https://online.banking.example.test/accounts"
)

func boolPtr(v bool) *bool { return &v }

func startLoopbackDevToolsDouble(t *testing.T) *browsermcp.LoopbackDevToolsServer {
	t.Helper()
	srv, err := browsermcp.NewLoopbackDevToolsServer(browsermcp.Config{
		MountPrefix: "/fake/browser-mcp",
	})
	if err != nil {
		t.Fatalf("start loopback devtools double: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

func enabledConfig(endpoint string, opts ...func(*devtools.Config)) devtools.Config {
	cfg := devtools.Config{
		OrgEnabled: true,
		EnvLookup: func(key string) (string, bool) {
			if key == devtools.EnvChromeDevToolsEnabled {
				return "true", true
			}
			return "", false
		},
		RunsOn:      ports.BrowserRunsOnHost,
		EndpointURL: endpoint,
		Now:         func() time.Time { return time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC) },
	}
	for _, fn := range opts {
		if fn != nil {
			fn(&cfg)
		}
	}
	return cfg
}

func defaultAllowlistedOpenReq(endpoint string) ports.BrowserOpenRequest {
	return ports.BrowserOpenRequest{
		AccountID:         "acct-acme",
		BotID:             "bot-atlas",
		RunID:             "run-devtools-01",
		SiteOrigin:        fakeAllowlistedOrigin,
		EndpointURL:       endpoint,
		OriginAllowlist:   []string{fakeAllowlistedOrigin},
		TabAllowlist:      []string{fakeAllowlistedTabID},
		LocalOptInEnabled: true,
		SnapshotFirst:     true,
		ScreenshotMode:    ports.BrowserScreenshotOnDemand,
	}
}

// AC1: Given BROWSER_CHROME_DEVTOOLS_ENABLED=false (default), when a bot
// attempts to open chrome-devtools-mcp, then it fails closed with
// ErrBrowserBackendDisabled.
func TestAC1_DisabledByDefaultFailsClosed(t *testing.T) {
	srv := startLoopbackDevToolsDouble(t)
	ctx := context.Background()

	t.Run("zero_value_config_fails_closed", func(t *testing.T) {
		b := devtools.New(devtools.Config{
			EndpointURL: srv.URL(),
			EnvLookup:   func(string) (string, bool) { return "", false },
		})
		defer func() { _ = b.Close() }()

		health, err := b.Health(ctx)
		if err != nil {
			t.Fatalf("Health() error = %v", err)
		}
		if health.State != ports.BrowserHealthDisabled {
			t.Fatalf("Health().State = %q, want %q", health.State, ports.BrowserHealthDisabled)
		}

		if _, err := b.Open(ctx, defaultAllowlistedOpenReq(srv.URL())); !errors.Is(err, ports.ErrBrowserBackendDisabled) {
			t.Fatalf("Open(zero config) error = %v, want ErrBrowserBackendDisabled", err)
		}
	})

	t.Run("env_false_fails_closed_even_when_org_and_req_enabled", func(t *testing.T) {
		b := devtools.New(devtools.Config{
			OrgEnabled:  true,
			EndpointURL: srv.URL(),
			EnvLookup: func(key string) (string, bool) {
				if key == devtools.EnvChromeDevToolsEnabled {
					return "false", true
				}
				return "", false
			},
		})
		defer func() { _ = b.Close() }()

		if _, err := b.Open(ctx, defaultAllowlistedOpenReq(srv.URL())); !errors.Is(err, ports.ErrBrowserBackendDisabled) {
			t.Fatalf("Open(env=false) error = %v, want ErrBrowserBackendDisabled", err)
		}
	})

	t.Run("org_disabled_fails_closed_even_when_env_true", func(t *testing.T) {
		b := devtools.New(devtools.Config{
			OrgEnabled:  false,
			DeviceOptIn: boolPtr(true),
			EndpointURL: srv.URL(),
		})
		defer func() { _ = b.Close() }()

		if _, err := b.Open(ctx, defaultAllowlistedOpenReq(srv.URL())); !errors.Is(err, ports.ErrBrowserBackendDisabled) {
			t.Fatalf("Open(org disabled) error = %v, want ErrBrowserBackendDisabled", err)
		}
	})

	t.Run("request_local_opt_in_false_fails_closed", func(t *testing.T) {
		b := devtools.New(enabledConfig(srv.URL()))
		defer func() { _ = b.Close() }()

		req := defaultAllowlistedOpenReq(srv.URL())
		req.LocalOptInEnabled = false
		if _, err := b.Open(ctx, req); !errors.Is(err, ports.ErrBrowserBackendDisabled) {
			t.Fatalf("Open(req.LocalOptInEnabled=false) error = %v, want ErrBrowserBackendDisabled", err)
		}
	})

	t.Run("non_host_placement_fails_closed", func(t *testing.T) {
		b := devtools.New(enabledConfig(srv.URL(), func(c *devtools.Config) {
			c.RunsOn = ports.BrowserRunsOnComputer
		}))
		defer func() { _ = b.Close() }()

		if _, err := b.Open(ctx, defaultAllowlistedOpenReq(srv.URL())); !errors.Is(err, ports.ErrBrowserBackendDisabled) {
			t.Fatalf("Open(RunsOn=computer) error = %v, want ErrBrowserBackendDisabled", err)
		}
	})
}

// AC2: Given a configured CDP URL on 0.0.0.0:9222 or a non-loopback IP,
// when Open runs, then it fails closed with ErrNonLoopbackDevToolsRefused.
func TestAC2_LoopbackOnlyCDPEnforcement(t *testing.T) {
	srv := startLoopbackDevToolsDouble(t)
	ctx := context.Background()

	rejectedEndpoints := []string{
		"",
		"http://0.0.0.0:9222",
		"0.0.0.0:9222",
		"ws://0.0.0.0:9222/devtools/browser/main",
		"http://[::]:9222",
		"http://192.168.1.50:9222",
		"http://10.0.0.5:9222",
		"http://172.16.0.10:9222",
		"http://169.254.169.254:9222",
		"http://8.8.8.8:9222",
		"http://[::ffff:192.168.1.1]:9222",
		"http://[fe80::1]:9222",
		"http://[2001:db8::1]:9222",
		"http://remote.example.test:9222",
		"http://127.0.0.1.nip.io:9222",
		"http://localhost.evil.test:9222",
		"http://user:pass@127.0.0.1:9222",
		"ftp://127.0.0.1:9222",
		"file:///etc/passwd",
		"http://127.0.0.1:9222\r\nX-Injected: 1",
	}

	b := devtools.New(enabledConfig(""))
	defer func() { _ = b.Close() }()

	for _, ep := range rejectedEndpoints {
		t.Run("reject_"+ep, func(t *testing.T) {
			if err := devtools.ValidateLoopbackEndpoint(ep); !errors.Is(err, ports.ErrNonLoopbackDevToolsRefused) {
				t.Fatalf("ValidateLoopbackEndpoint(%q) = %v, want ErrNonLoopbackDevToolsRefused", ep, err)
			}
			req := defaultAllowlistedOpenReq(ep)
			if _, err := b.Open(ctx, req); !errors.Is(err, ports.ErrNonLoopbackDevToolsRefused) {
				t.Fatalf("Open(%q) = %v, want ErrNonLoopbackDevToolsRefused", ep, err)
			}
		})
	}

	acceptedEndpoints := []string{
		"http://127.0.0.1:9222",
		"127.0.0.1:9222",
		"http://[::1]:9222",
		"[::1]:9222",
		"ws://127.0.0.1:9222/devtools/page/tab-1",
		"ws://[::1]:9222/devtools/page/tab-1",
		"http://localhost:9222",
		"pipe",
		"--remote-debugging-pipe",
	}
	for _, ep := range acceptedEndpoints {
		if err := devtools.ValidateLoopbackEndpoint(ep); err != nil {
			t.Fatalf("ValidateLoopbackEndpoint(%q) unexpected error = %v", ep, err)
		}
	}

	t.Run("ipv6_loopback_listener_connects_cleanly", func(t *testing.T) {
		ln6, err := net.Listen("tcp6", "[::1]:0")
		if err != nil {
			t.Skipf("IPv6 loopback unavailable in this test environment: %v", err)
		}
		h := browsermcp.NewHandlerWithConfig(browsermcp.Config{
			MountPrefix:             "/fake/browser-mcp",
			EnforceLoopbackDevTools: true,
		})
		ts := httptest.NewUnstartedServer(h)
		ts.Listener = ln6
		ts.Start()
		defer ts.Close()

		ep6 := ts.URL + "/fake/browser-mcp/devtools"
		b6 := devtools.New(enabledConfig(ep6))
		defer func() { _ = b6.Close() }()

		sess, err := b6.Open(ctx, defaultAllowlistedOpenReq(ep6))
		if err != nil {
			t.Fatalf("Open([::1]) error = %v", err)
		}
		defer func() { _ = sess.Close() }()

		tabs, err := sess.Tabs(ctx)
		if err != nil {
			t.Fatalf("Tabs([::1]) error = %v", err)
		}
		if len(tabs) != 1 || tabs[0].ID != fakeAllowlistedTabID {
			t.Fatalf("Tabs([::1]) = %+v, want single allowlisted tab", tabs)
		}
	})

	t.Run("non_loopback_websocket_debugger_url_from_json_list_is_refused", func(t *testing.T) {
		// Even if a local /json/list lies and advertises a remote webSocketDebuggerUrl,
		// the adapter MUST refuse to dial it with ErrNonLoopbackDevToolsRefused.
		badServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/json/list") {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode([]map[string]any{
					{
						"id":                   fakeAllowlistedTabID,
						"type":                 "page",
						"title":                "Portal",
						"url":                  fakeAllowlistedOrigin + "/dashboard",
						"webSocketDebuggerUrl": "ws://169.254.169.254:9222/devtools/page/" + fakeAllowlistedTabID,
					},
				})
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		defer badServer.Close()

		bBad := devtools.New(enabledConfig(badServer.URL))
		defer func() { _ = bBad.Close() }()

		if _, err := bBad.Open(ctx, defaultAllowlistedOpenReq(badServer.URL)); !errors.Is(err, ports.ErrNonLoopbackDevToolsRefused) {
			t.Fatalf("Open(malicious remote ws URL) = %v, want ErrNonLoopbackDevToolsRefused", err)
		}
	})

	t.Run("loopback_http_redirect_to_external_host_is_refused", func(t *testing.T) {
		redirServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
		}))
		defer redirServer.Close()

		bRedir := devtools.New(enabledConfig(redirServer.URL))
		defer func() { _ = bRedir.Close() }()

		if _, err := bRedir.Open(ctx, defaultAllowlistedOpenReq(redirServer.URL)); !errors.Is(err, ports.ErrNonLoopbackDevToolsRefused) {
			t.Fatalf("Open(redirect to metadata IP) = %v, want ErrNonLoopbackDevToolsRefused", err)
		}
	})

	// Sanity check: valid 127.0.0.1 loopback server connects cleanly.
	bGood := devtools.New(enabledConfig(srv.URL()))
	defer func() { _ = bGood.Close() }()
	health, err := bGood.Health(ctx)
	if err != nil || health.State != ports.BrowserHealthHealthy {
		t.Fatalf("Health(loopback) = %+v, err=%v; want healthy", health, err)
	}
}

// AC3: Given /fake/browser-mcp/devtools serving 3 tabs (allowlisted portal,
// unconsented personal tab, banking tab), when the agent calls Tabs or Navigate,
// then ONLY the allowlisted tab is visible; targeting the personal tab returns
// ErrTabConsentRequired; targeting the banking tab or chrome://settings returns
// ErrSiteBlocked — with zero unconsented tab title/URL leakage in errors, logs, or audits.
func TestAC3_TabOriginAllowlistAndHardBlocklist(t *testing.T) {
	srv := startLoopbackDevToolsDouble(t)
	ctx := context.Background()

	var (
		logBuf   bytes.Buffer
		auditMu  sync.Mutex
		auditEvs []devtools.AuditEvent
	)
	logger := telemetry.NewLogger(
		"hugod",
		telemetry.WithLogOutput(&logBuf),
		telemetry.WithDisableOTelLogBridge(),
	)

	b := devtools.New(enabledConfig(srv.URL(), func(c *devtools.Config) {
		c.Logger = logger
		c.AuditHook = func(_ context.Context, ev devtools.AuditEvent) {
			auditMu.Lock()
			auditEvs = append(auditEvs, ev)
			auditMu.Unlock()
		}
	}))
	defer func() { _ = b.Close() }()

	sessRaw, err := b.Open(ctx, defaultAllowlistedOpenReq(srv.URL()))
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer func() { _ = sessRaw.Close() }()
	sess := sessRaw.(*devtools.Session)

	// 1. Tabs() MUST expose ONLY the allowlisted portal tab.
	tabs, err := sess.Tabs(ctx)
	if err != nil {
		t.Fatalf("Tabs() error = %v", err)
	}
	if len(tabs) != 1 {
		t.Fatalf("Tabs() returned %d tabs (%+v), want exactly 1 allowlisted tab", len(tabs), tabs)
	}
	if tabs[0].ID != fakeAllowlistedTabID || tabs[0].Origin != fakeAllowlistedOrigin {
		t.Fatalf("Tabs()[0] = %+v, want id=%q origin=%q", tabs[0], fakeAllowlistedTabID, fakeAllowlistedOrigin)
	}

	// 2. Targeting the unconsented personal tab (by tab ID and by Navigate URL) returns ErrTabConsentRequired.
	if _, err := sess.SelectTab(ctx, fakePersonalTabID); !errors.Is(err, ports.ErrTabConsentRequired) {
		t.Fatalf("SelectTab(personal) error = %v, want ErrTabConsentRequired", err)
	} else if strings.Contains(err.Error(), fakePersonalTitle) || strings.Contains(err.Error(), fakePersonalURL) {
		t.Fatalf("SelectTab(personal) error leaked unconsented tab metadata: %v", err)
	}

	if _, err := sess.Navigate(ctx, fakePersonalURL, ports.BrowserNavigateOpts{}); !errors.Is(err, ports.ErrTabConsentRequired) {
		t.Fatalf("Navigate(personal URL) error = %v, want ErrTabConsentRequired", err)
	} else if strings.Contains(err.Error(), fakePersonalURL) {
		t.Fatalf("Navigate(personal URL) error leaked URL: %v", err)
	}

	// 3. Targeting the sensitive banking tab (by tab ID) or any hard-blocked URL returns ErrSiteBlocked.
	if _, err := sess.SelectTab(ctx, fakeBankingTabID); !errors.Is(err, ports.ErrSiteBlocked) {
		t.Fatalf("SelectTab(banking) error = %v, want ErrSiteBlocked", err)
	} else if strings.Contains(err.Error(), fakeBankingTitle) || strings.Contains(err.Error(), fakeBankingURL) {
		t.Fatalf("SelectTab(banking) error leaked banking tab metadata: %v", err)
	}

	hardBlockedURLs := []string{
		fakeBankingURL,
		"chrome://settings",
		"CHROME://extensions",
		"chrome-extension://abcdefghijklmnop/popup.html",
		"chrome-untrusted://terminal",
		"devtools://devtools/bundled/inspector.html",
		"edge://settings",
		"about:config",
		"file:///etc/passwd",
		"view-source:chrome://settings",
		"view-source:https://secure.chase.com/web/auth",
		"javascript:alert(1)",
		"data:text/html,<script>alert(1)</script>",
		"https://my.1password.com/vault",
		"https://vault.bitwarden.com/#/vault",
		"https://lastpass.com/vault",
		"https://app.dashlane.com/",
		"https://secure.chase.com/web/auth",
		"https://mychart.examplehealth.org/login",
		// Cloud metadata IPs and hostnames (AWS/GCP/Azure/Alibaba, IPv4/IPv6/obfuscated).
		"http://169.254.169.254/latest/meta-data/",
		"http://169.254.170.2/v2/credentials",
		"http://[::ffff:169.254.169.254]/latest/meta-data/",
		"http://[fd00:ec2::254]/latest/meta-data/",
		"http://[fe80::1]/",
		"http://100.100.100.200/latest/meta-data/",
		"http://metadata.google.internal/computeMetadata/v1/",
		"http://metadata.goog/computeMetadata/v1/",
		"http://2852039166/latest/meta-data/",
		"http://0xa9fea9fe/latest/meta-data/",
	}
	for _, blocked := range hardBlockedURLs {
		if _, err := sess.Navigate(ctx, blocked, ports.BrowserNavigateOpts{}); !errors.Is(err, ports.ErrSiteBlocked) {
			t.Fatalf("Navigate(%q) error = %v, want ErrSiteBlocked", blocked, err)
		}
	}

	// 4. Non-overridable guarantee: even if someone puts the banking tab/origin or
	// metadata IP into the allowlists, blocklist STILL returns ErrSiteBlocked and Tabs() hides it.
	overrideReq := ports.BrowserOpenRequest{
		AccountID:   "acct-acme",
		BotID:       "bot-atlas",
		RunID:       "run-devtools-override",
		EndpointURL: srv.URL(),
		OriginAllowlist: []string{
			"https://online.banking.example.test",
			"http://169.254.169.254",
			"*",
		},
		TabAllowlist:      []string{fakeBankingTabID, "*"},
		LocalOptInEnabled: true,
	}
	overrideSessRaw, err := b.Open(ctx, overrideReq)
	if err != nil {
		t.Fatalf("Open(override attempt) error = %v", err)
	}
	defer func() { _ = overrideSessRaw.Close() }()
	overrideSess := overrideSessRaw.(*devtools.Session)

	overrideTabs, err := overrideSess.Tabs(ctx)
	if err != nil {
		t.Fatalf("Tabs(override attempt) error = %v", err)
	}
	if len(overrideTabs) != 0 {
		t.Fatalf("Tabs(override attempt with banking + wildcard) = %+v, want 0 (non-overridable blocklist + wildcard refused)", overrideTabs)
	}
	if _, err := overrideSess.SelectTab(ctx, fakeBankingTabID); !errors.Is(err, ports.ErrSiteBlocked) {
		t.Fatalf("SelectTab(banking even when allowlisted) = %v, want ErrSiteBlocked", err)
	}
	if _, err := overrideSess.Navigate(ctx, "http://169.254.169.254/latest/meta-data/", ports.BrowserNavigateOpts{}); !errors.Is(err, ports.ErrSiteBlocked) {
		t.Fatalf("Navigate(metadata IP even when allowlisted) = %v, want ErrSiteBlocked", err)
	}
	// Wildcard "*" in allowlist MUST NOT consent to personal tab.
	if _, err := overrideSess.SelectTab(ctx, fakePersonalTabID); !errors.Is(err, ports.ErrTabConsentRequired) {
		t.Fatalf("SelectTab(personal with wildcard allowlist) = %v, want ErrTabConsentRequired", err)
	}

	// 5. Verify zero unconsented/blocked tab titles or URLs leaked into logs or audit events.
	logged := logBuf.String()
	for _, secretMeta := range []string{fakePersonalTitle, fakePersonalURL, fakeBankingTitle, fakeBankingURL} {
		if strings.Contains(logged, secretMeta) {
			t.Fatalf("structured logs leaked unconsented/blocked tab metadata %q:\n%s", secretMeta, logged)
		}
	}
	auditMu.Lock()
	auditJSON, _ := json.Marshal(auditEvs)
	auditMu.Unlock()
	for _, secretMeta := range []string{fakePersonalTitle, fakePersonalURL, fakeBankingTitle, fakeBankingURL} {
		if strings.Contains(string(auditJSON), secretMeta) {
			t.Fatalf("audit events leaked unconsented/blocked tab metadata %q:\n%s", secretMeta, string(auditJSON))
		}
	}
}

// AC4: Given an allowlisted tab read via chrome-devtools-mcp, when Snapshot
// returns, then the session marks the run tainted=true and RevokeAllTabs()
// immediately terminates active CDP control.
func TestAC4_UntrustedTaintTaggingAndRevokeAllTabs(t *testing.T) {
	srv := startLoopbackDevToolsDouble(t)
	ctx := context.Background()

	tracker := taint.New()
	var (
		bannerMu sync.Mutex
		banners  []devtools.ControlBannerState
	)

	b := devtools.New(enabledConfig(srv.URL(), func(c *devtools.Config) {
		c.TaintTracker = tracker
		c.BannerObserver = func(state devtools.ControlBannerState) {
			bannerMu.Lock()
			banners = append(banners, state)
			bannerMu.Unlock()
		}
	}))
	defer func() { _ = b.Close() }()

	req := defaultAllowlistedOpenReq(srv.URL())
	req.RunID = "run-taint-ac4"
	sessRaw, err := b.Open(ctx, req)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	sess := sessRaw.(*devtools.Session)

	// Active-control banner MUST be active once attached to the allowlisted tab.
	banner := b.ControlBanner()
	if !banner.Active || banner.ActiveTabID != fakeAllowlistedTabID || banner.ActiveOrigin != fakeAllowlistedOrigin || banner.Message == "" {
		t.Fatalf("ControlBanner() while attached = %+v, want Active=true on allowlisted tab with text label", banner)
	}

	// Run starts untainted before any DOM/a11y/console/network read.
	if tainted, err := tracker.Tainted(ctx, req.RunID); err != nil || tainted {
		t.Fatalf("Tainted(before Snapshot) = (%v, %v), want (false, nil)", tainted, err)
	}

	// Snapshot reads untrusted DOM/a11y and MUST mark both Snapshot.Tainted and tracker tainted=true.
	snap, err := sess.Snapshot(ctx, ports.BrowserSnapshotOpts{})
	if err != nil {
		t.Fatalf("Snapshot() error = %v", err)
	}
	if !snap.Tainted {
		t.Fatal("Snapshot().Tainted = false, want true")
	}
	if !sess.Tainted() {
		t.Fatal("Session.Tainted() = false after Snapshot, want true")
	}
	if tainted, err := tracker.Tainted(ctx, req.RunID); err != nil || !tainted {
		t.Fatalf("tracker.Tainted(after Snapshot) = (%v, %v), want (true, nil)", tainted, err)
	}

	// Verify integration with POL-TAINT Guard: tainted run is hard-blocked from expanding DevTools allowlist.
	guard := taint.NewGuard(ports.AllowAllPolicy{}, tracker)
	dec, err := guard.Decide(ctx, ports.PolicyRequest{
		AccountID: req.AccountID,
		BotID:     req.BotID,
		RunID:     req.RunID,
		Mode:      ports.PolicyModeFull,
		Call: ports.ToolCall{
			ID:        "tc-expand",
			Name:      "update_devtools_allowlist",
			Arguments: json.RawMessage(`{"origin_allowlist":["https://mail.personal.example.test"]}`),
		},
	})
	if err != nil {
		t.Fatalf("taint.Guard.Decide() error = %v", err)
	}
	if dec.Outcome != ports.PolicyOutcomeDeny || dec.RuleID != taint.RuleHardBlockBrowserPolicy {
		t.Fatalf("taint.Guard decision = %+v, want deny (%s)", dec, taint.RuleHardBlockBrowserPolicy)
	}

	// Console and network reads also propagate taint cleanly on a second run.
	req2 := defaultAllowlistedOpenReq(srv.URL())
	req2.RunID = "run-taint-console-net"
	sess2Raw, err := b.Open(ctx, req2)
	if err != nil {
		t.Fatalf("Open(sess2) error = %v", err)
	}
	sess2 := sess2Raw.(*devtools.Session)
	if _, err := sess2.ReadConsole(ctx); err != nil {
		t.Fatalf("ReadConsole() error = %v", err)
	}
	if tainted, err := tracker.Tainted(ctx, req2.RunID); err != nil || !tainted {
		t.Fatalf("tracker.Tainted(after ReadConsole) = (%v, %v), want (true, nil)", tainted, err)
	}
	if _, err := sess2.ReadNetwork(ctx); err != nil {
		t.Fatalf("ReadNetwork() error = %v", err)
	}
	if b.ActiveSessions() != 2 {
		t.Fatalf("ActiveSessions() = %d, want 2", b.ActiveSessions())
	}

	// RevokeAllTabs() immediately terminates ALL active CDP control and clears the banner.
	if err := b.RevokeAllTabs(); err != nil {
		t.Fatalf("RevokeAllTabs() error = %v", err)
	}
	if b.ActiveSessions() != 0 {
		t.Fatalf("ActiveSessions() after RevokeAllTabs = %d, want 0", b.ActiveSessions())
	}
	if b.ControlBanner().Active {
		t.Fatalf("ControlBanner().Active = true after RevokeAllTabs, want false")
	}
	if sess.BannerState().Active || sess2.BannerState().Active {
		t.Fatal("session BannerState().Active = true after RevokeAllTabs, want false")
	}

	// Subsequent CDP operations on revoked sessions fail immediately with ErrBrowserSessionClosed.
	if _, err := sess.Snapshot(ctx, ports.BrowserSnapshotOpts{}); !errors.Is(err, ports.ErrBrowserSessionClosed) {
		t.Fatalf("Snapshot() after RevokeAllTabs error = %v, want ErrBrowserSessionClosed", err)
	}
	if _, err := sess2.Navigate(ctx, fakeAllowlistedOrigin+"/dashboard", ports.BrowserNavigateOpts{}); !errors.Is(err, ports.ErrBrowserSessionClosed) {
		t.Fatalf("Navigate() after RevokeAllTabs error = %v, want ErrBrowserSessionClosed", err)
	}

	bannerMu.Lock()
	sawActive := false
	sawInactive := false
	for _, st := range banners {
		if st.Active {
			sawActive = true
		} else {
			sawInactive = true
		}
	}
	bannerMu.Unlock()
	if !sawActive || !sawInactive {
		t.Fatalf("BannerObserver transitions missing active=%v inactive=%v", sawActive, sawInactive)
	}
}

// AC5: Verify ports.BrowserBackend conformance suite passes against the real
// loopback hugo-fakes DevTools double, --remote-debugging-pipe transport works,
// password typing is never leaked, and concurrent RevokeAllTabs is race-free.
func TestAC5_ConformanceSuitePipeAndConcurrency(t *testing.T) {
	t.Run("ports_browser_conformance_suite", func(t *testing.T) {
		conformance.RunBackendSuite(t, conformance.BackendSuite{
			TestURL: fakeAllowlistedOrigin + "/login",
			NewBackend: func(t *testing.T) ports.BrowserBackend {
				srv := startLoopbackDevToolsDouble(t)
				t.Setenv(devtools.EnvChromeDevToolsEnabled, "true")
				return devtools.New(devtools.Config{
					OrgEnabled:  true,
					RunsOn:      ports.BrowserRunsOnHost,
					EndpointURL: srv.URL(),
				})
			},
			OpenRequest: func(_ ports.BrowserBackendKind) ports.BrowserOpenRequest {
				return ports.BrowserOpenRequest{
					AccountID:         "acct-acme",
					BotID:             "bot-atlas",
					RunID:             "run-conformance",
					SiteOrigin:        fakeAllowlistedOrigin,
					OriginAllowlist:   []string{fakeAllowlistedOrigin},
					TabAllowlist:      []string{fakeAllowlistedTabID},
					LocalOptInEnabled: true,
					SnapshotFirst:     true,
					ScreenshotMode:    ports.BrowserScreenshotOnDemand,
				}
			},
		})
	})

	t.Run("remote_debugging_pipe_transport", func(t *testing.T) {
		ctx := context.Background()
		b := devtools.New(enabledConfig("--remote-debugging-pipe", func(c *devtools.Config) {
			c.PipeOpener = func(context.Context) (io.ReadWriteCloser, error) {
				return newMockCDPPipe(), nil
			}
		}))
		defer func() { _ = b.Close() }()

		health, err := b.Health(ctx)
		if err != nil || health.State != ports.BrowserHealthHealthy {
			t.Fatalf("Health(pipe) = %+v, err=%v; want healthy", health, err)
		}

		req := defaultAllowlistedOpenReq("--remote-debugging-pipe")
		req.RunID = "run-pipe-01"
		sess, err := b.Open(ctx, req)
		if err != nil {
			t.Fatalf("Open(pipe) error = %v", err)
		}
		defer func() { _ = sess.Close() }()

		tabs, err := sess.Tabs(ctx)
		if err != nil {
			t.Fatalf("Tabs(pipe) error = %v", err)
		}
		if len(tabs) != 1 || tabs[0].ID != fakeAllowlistedTabID {
			t.Fatalf("Tabs(pipe) = %+v, want only allowlisted tab", tabs)
		}

		snap, err := sess.Snapshot(ctx, ports.BrowserSnapshotOpts{})
		if err != nil {
			t.Fatalf("Snapshot(pipe) error = %v", err)
		}
		if !snap.Tainted || len(snap.Nodes) == 0 {
			t.Fatalf("Snapshot(pipe) = %+v, want tainted non-empty nodes", snap)
		}
		if tainted, err := b.TaintTracker().Tainted(ctx, req.RunID); err != nil || !tainted {
			t.Fatalf("TaintTracker(pipe) = (%v, %v), want (true, nil)", tainted, err)
		}
	})

	t.Run("screenshot_disabled_and_concurrent_revoke_race_free", func(t *testing.T) {
		srv := startLoopbackDevToolsDouble(t)
		ctx := context.Background()
		b := devtools.New(enabledConfig(srv.URL()))
		defer func() { _ = b.Close() }()

		req := defaultAllowlistedOpenReq(srv.URL())
		req.ScreenshotMode = ports.BrowserScreenshotDisabled
		sess, err := b.Open(ctx, req)
		if err != nil {
			t.Fatalf("Open() error = %v", err)
		}
		if _, err := sess.Screenshot(ctx, ports.BrowserScreenshotOpts{}); !errors.Is(err, ports.ErrScreenshotDisabled) {
			t.Fatalf("Screenshot(disabled) error = %v, want ErrScreenshotDisabled", err)
		}

		// Concurrent snapshots and RevokeAllTabs must complete cleanly under -race.
		var wg sync.WaitGroup
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for range 5 {
					_, _ = sess.Snapshot(ctx, ports.BrowserSnapshotOpts{})
				}
			}()
		}
		time.Sleep(2 * time.Millisecond)
		if err := b.RevokeAllTabs(); err != nil {
			t.Fatalf("RevokeAllTabs() error = %v", err)
		}
		wg.Wait()
	})
}

// mockCDPPipe emulates Chrome's `--remote-debugging-pipe` null-delimited CDP
// JSON-RPC channel over an in-memory duplex pipe pair.
type mockCDPPipe struct {
	clientR *io.PipeReader
	clientW *io.PipeWriter
	serverR *io.PipeReader
	serverW *io.PipeWriter
	once    sync.Once
}

func newMockCDPPipe() *mockCDPPipe {
	cR, sW := io.Pipe()
	sR, cW := io.Pipe()
	p := &mockCDPPipe{
		clientR: cR,
		clientW: cW,
		serverR: sR,
		serverW: sW,
	}
	go p.serve()
	return p
}

func (p *mockCDPPipe) Read(b []byte) (int, error)  { return p.clientR.Read(b) }
func (p *mockCDPPipe) Write(b []byte) (int, error) { return p.clientW.Write(b) }
func (p *mockCDPPipe) Close() error {
	p.once.Do(func() {
		_ = p.clientW.Close()
		_ = p.clientR.Close()
		_ = p.serverW.Close()
		_ = p.serverR.Close()
	})
	return nil
}

func (p *mockCDPPipe) serve() {
	reader := bufio.NewReader(p.serverR)
	curURL := fakeAllowlistedOrigin + "/dashboard"
	for {
		line, err := reader.ReadBytes(0)
		if err != nil {
			return
		}
		var req struct {
			ID     int64           `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(bytes.TrimSuffix(line, []byte{0}), &req); err != nil {
			continue
		}
		var result any
		switch req.Method {
		case "Target.getTargets":
			result = map[string]any{
				"targetInfos": []map[string]any{
					{"targetId": fakeAllowlistedTabID, "type": "page", "title": "Acme Corp Portal", "url": curURL},
					{"targetId": fakePersonalTabID, "type": "page", "title": fakePersonalTitle, "url": fakePersonalURL},
					{"targetId": fakeBankingTabID, "type": "page", "title": fakeBankingTitle, "url": fakeBankingURL},
				},
			}
		case "DOM.getDocument":
			result = map[string]any{"root": map[string]any{"documentURL": curURL}}
		case "Accessibility.getFullAXTree":
			result = map[string]any{
				"nodes": []map[string]any{
					{"nodeId": "root", "role": map[string]any{"value": "RootWebArea"}, "name": map[string]any{"value": "Acme Corp Portal"}},
					{"nodeId": "e1", "role": map[string]any{"value": "heading"}, "name": map[string]any{"value": "Acme Portal"}},
					{"nodeId": "e2", "role": map[string]any{"value": "textbox"}, "name": map[string]any{"value": "Password"}, "value": map[string]any{"value": "secret-should-be-masked"}},
				},
			}
		default:
			result = map[string]any{}
		}
		raw, _ := json.Marshal(map[string]any{"id": req.ID, "result": result})
		if _, err := p.serverW.Write(append(raw, 0)); err != nil {
			return
		}
	}
}

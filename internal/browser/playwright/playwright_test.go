package playwright

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/hugo-ai/hugo/cmd/hugo-fakes/browsermcp"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/browser/conformance"
)

func newFakePlaywrightServer(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	h := browsermcp.NewHandlerWithConfig(browsermcp.Config{
		MountPrefix: "/fake/browser-mcp",
	})
	mux := http.NewServeMux()
	mux.Handle("/fake/browser-mcp/", http.StripPrefix("/fake/browser-mcp", h))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, srv.URL + "/fake/browser-mcp/playwright"
}

// TestAC1_StatelessA11yTreeFirstAndZeroCookieLeakage verifies Tier 1 stateless
// Playwright MCP: fresh isolated sessions, zero cookie leakage across runs,
// compact a11y refs without auto-screenshots, on-demand screenshot cap of 3 and
// disabled refusal, sensitive-input masking, sticky taint tagging blocking
// browser-policy mutation, OTel metric cardinality (no entity IDs), and zero
// secret/content leakage into logs.
func TestAC1_StatelessA11yTreeFirstAndZeroCookieLeakage(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, endpoint := newFakePlaywrightServer(t)

	var logBuf bytes.Buffer
	logger := telemetry.NewLogger(
		"playwright-test",
		telemetry.WithLogOutput(&logBuf),
		telemetry.WithDisableOTelLogBridge(),
	)

	reader := metric.NewManualReader()
	mp := metric.NewMeterProvider(metric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })

	tracker := taint.New()
	backend, err := NewStatelessBackend(Config{
		EndpointURL:    endpoint,
		Logger:         logger,
		Meter:          mp.Meter("playwright-test"),
		Taint:          tracker,
		MaxScreenshots: 3,
	})
	if err != nil {
		t.Fatalf("NewStatelessBackend: %v", err)
	}
	t.Cleanup(func() { _ = backend.Close() })

	// Capabilities check: Tier 1 stateless a11y-tree-first, no persistent profile.
	if backend.Kind() != ports.BrowserBackendPlaywrightMCP {
		t.Fatalf("Kind = %q, want %q", backend.Kind(), ports.BrowserBackendPlaywrightMCP)
	}
	caps := backend.Capabilities()
	if !caps.AccessibilityTree || caps.PersistentContext || caps.Tier != ports.BrowserTierStateless {
		t.Fatalf("unexpected Tier 1 capabilities: %+v", caps)
	}

	// Open session 1, set a cookie, read a11y snapshot, type a secret password.
	sess1, err := backend.Open(ctx, ports.BrowserOpenRequest{
		AccountID:      "acct-acme",
		BotID:          "bot-atlas",
		RunID:          "run-ac1-1",
		SiteOrigin:     "https://portal.acme.test",
		SnapshotFirst:  true,
		ScreenshotMode: ports.BrowserScreenshotOnDemand,
	})
	if err != nil {
		t.Fatalf("Open(sess1): %v", err)
	}
	pwSess1, ok := sess1.(*Session)
	if !ok {
		t.Fatalf("expected *Session, got %T", sess1)
	}

	if err := pwSess1.SetCookie(ctx, "acme_session", "top-secret-cookie-value-991"); err != nil {
		t.Fatalf("SetCookie: %v", err)
	}
	cookies1, err := pwSess1.Cookies(ctx)
	if err != nil {
		t.Fatalf("Cookies(sess1): %v", err)
	}
	if cookies1["acme_session"] != "top-secret-cookie-value-991" {
		t.Fatalf("expected cookie in sess1, got %v", cookies1)
	}

	page, err := sess1.Navigate(ctx, "https://portal.acme.test/login", ports.BrowserNavigateOpts{})
	if err != nil {
		t.Fatalf("Navigate: %v", err)
	}
	if page.URL != "https://portal.acme.test/login" {
		t.Fatalf("page.URL = %q, want login URL", page.URL)
	}

	// Taint tracker must now mark run-ac1-1 tainted with SourceBrowser.
	tainted, err := tracker.Tainted(ctx, "run-ac1-1")
	if err != nil || !tainted {
		t.Fatalf("expected run-ac1-1 to be tainted after browser read, tainted=%v err=%v", tainted, err)
	}
	// Taint guard must hard-block browser routing policy mutation after the read.
	guard := taint.NewGuard(ports.AllowAllPolicy{}, tracker)
	decision, err := guard.Decide(ctx, ports.PolicyRequest{
		AccountID: "acct-acme",
		BotID:     "bot-atlas",
		RunID:     "run-ac1-1",
		Call:      ports.ToolCall{Name: "browser_routing_write"},
		Mode:      ports.PolicyModeFull,
	})
	if err != nil {
		t.Fatalf("guard.Decide: %v", err)
	}
	if decision.Outcome != ports.PolicyOutcomeDeny {
		t.Fatalf("expected taint hard-block deny for browser_routing_write, got %+v", decision)
	}

	// Snapshot returns compact a11y refs, Tainted=true, and zero screenshots taken.
	snap1, err := sess1.Snapshot(ctx, ports.BrowserSnapshotOpts{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if !snap1.Tainted || len(snap1.Nodes) == 0 {
		t.Fatalf("expected tainted non-empty snapshot, got %+v", snap1)
	}
	if pwSess1.ScreenshotCount() != 0 {
		t.Fatalf("expected 0 auto-screenshots, got %d", pwSess1.ScreenshotCount())
	}

	// Typing a secret into password ref e3 must mask it on subsequent snapshots.
	const secretPass = "SuperSecret!Password#42"
	if err := sess1.Type(ctx, "e3", secretPass, ports.BrowserTypeOpts{Secret: true}); err != nil {
		t.Fatalf("Type(secret): %v", err)
	}
	snap2, err := sess1.Snapshot(ctx, ports.BrowserSnapshotOpts{})
	if err != nil {
		t.Fatalf("Snapshot after secret type: %v", err)
	}
	for _, n := range snap2.Nodes {
		if strings.Contains(n.Value, secretPass) {
			t.Fatalf("secret leaked in snapshot node %+v", n)
		}
		if n.Ref == "e3" && n.Value != "" {
			t.Fatalf("expected masked (empty) value for sensitive node e3, got %q", n.Value)
		}
	}

	// On-demand screenshot cap: 3 succeed, 4th fails with ErrScreenshotLimitExceeded.
	for i := 1; i <= 3; i++ {
		shot, err := sess1.Screenshot(ctx, ports.BrowserScreenshotOpts{})
		if err != nil {
			t.Fatalf("Screenshot #%d failed: %v", i, err)
		}
		if !shot.Tainted || len(shot.Data) == 0 {
			t.Fatalf("Screenshot #%d invalid: %+v", i, shot)
		}
	}
	if _, err := sess1.Screenshot(ctx, ports.BrowserScreenshotOpts{}); !errors.Is(err, ErrScreenshotLimitExceeded) {
		t.Fatalf("4th screenshot err = %v, want ErrScreenshotLimitExceeded", err)
	}

	if err := sess1.Close(); err != nil {
		t.Fatalf("Close(sess1): %v", err)
	}

	// Open session 2 with screenshot_mode=disabled: zero cookie leakage & refused screenshot.
	sess2, err := backend.Open(ctx, ports.BrowserOpenRequest{
		AccountID:      "acct-acme",
		BotID:          "bot-atlas",
		RunID:          "run-ac1-2",
		SiteOrigin:     "https://portal.acme.test",
		SnapshotFirst:  true,
		ScreenshotMode: ports.BrowserScreenshotDisabled,
	})
	if err != nil {
		t.Fatalf("Open(sess2): %v", err)
	}
	t.Cleanup(func() { _ = sess2.Close() })

	pwSess2 := sess2.(*Session)
	cookies2, err := pwSess2.Cookies(ctx)
	if err != nil {
		t.Fatalf("Cookies(sess2): %v", err)
	}
	if len(cookies2) != 0 {
		t.Fatalf("Tier 1 stateless session leaked cookies across runs: %v", cookies2)
	}
	if _, err := sess2.Screenshot(ctx, ports.BrowserScreenshotOpts{}); !errors.Is(err, ports.ErrScreenshotDisabled) {
		t.Fatalf("disabled screenshot err = %v, want ErrScreenshotDisabled", err)
	}

	// Verify OTel metrics: hugo.tool.calls emitted with ONLY tool_class & outcome (no IDs).
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("metric Collect: %v", err)
	}
	foundToolCalls := false
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "hugo.tool.calls" {
				continue
			}
			foundToolCalls = true
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("hugo.tool.calls unexpected data type %T", m.Data)
			}
			for _, dp := range sum.DataPoints {
				for _, kv := range dp.Attributes.ToSlice() {
					k := string(kv.Key)
					if k != "tool_class" && k != "outcome" {
						t.Fatalf("forbidden metric attribute %q on hugo.tool.calls", k)
					}
				}
			}
		}
	}
	if !foundToolCalls {
		t.Fatalf("expected hugo.tool.calls metric to be recorded")
	}

	// Logs must never contain the typed password or cookie value.
	logs := logBuf.String()
	if strings.Contains(logs, secretPass) || strings.Contains(logs, "top-secret-cookie-value-991") {
		t.Fatalf("sensitive value leaked into logs: %s", logs)
	}
}

// TestAC2_PersistentIsolatedProfilesAndCrashRecovery verifies Tier 2 persistent
// per-bot profiles: distinct 0700 directories per (account, bot), cross-restart
// cookie/state persistence without cross-bot leakage, path traversal & symlink
// escape rejection, concurrent profile lock conflict, and crash recovery of
// stale Chromium SingletonLock/SingletonCookie/SingletonSocket & dead-PID lockfiles.
func TestAC2_PersistentIsolatedProfilesAndCrashRecovery(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, endpoint := newFakePlaywrightServer(t)

	rootDir := t.TempDir()
	tracker := taint.New()

	newBackend := func() *Backend {
		b, err := NewPersistentBackend(Config{
			EndpointURL:    endpoint,
			ProfileRootDir: rootDir,
			Taint:          tracker,
		})
		if err != nil {
			t.Fatalf("NewPersistentBackend: %v", err)
		}
		return b
	}

	backend1 := newBackend()

	// Capabilities check: Tier 2 persistent isolated profile.
	if backend1.Kind() != ports.BrowserBackendPlaywrightPersistentMCP {
		t.Fatalf("Kind = %q, want %q", backend1.Kind(), ports.BrowserBackendPlaywrightPersistentMCP)
	}
	caps := backend1.Capabilities()
	if !caps.PersistentContext || !caps.AccessibilityTree || caps.Tier != ports.BrowserTierLocalPortal {
		t.Fatalf("unexpected Tier 2 capabilities: %+v", caps)
	}

	// Open persistent session for bot "atlas" under "acme".
	atlasSess1, err := backend1.Open(ctx, ports.BrowserOpenRequest{
		AccountID:         "acme",
		BotID:             "atlas",
		RunID:             "run-atlas-1",
		SiteOrigin:        "https://portal.acme.test",
		SnapshotFirst:     true,
		ScreenshotMode:    ports.BrowserScreenshotOnDemand,
		PersistentContext: true,
	})
	if err != nil {
		t.Fatalf("Open(atlas1): %v", err)
	}
	pwAtlas1 := atlasSess1.(*Session)
	atlasDir := pwAtlas1.ProfileDir()
	if atlasDir == "" {
		t.Fatalf("expected non-empty ProfileDir for persistent session")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(atlasDir)
		if err != nil {
			t.Fatalf("stat atlasDir: %v", err)
		}
		if info.Mode().Perm() != 0o700 {
			t.Fatalf("atlas profile dir mode = %o, want 0700", info.Mode().Perm())
		}
	}

	// Concurrent open on the exact same (acme, atlas) profile must fail with ErrConflict.
	if _, err := backend1.Open(ctx, ports.BrowserOpenRequest{
		AccountID:         "acme",
		BotID:             "atlas",
		RunID:             "run-atlas-concurrent",
		SiteOrigin:        "https://portal.acme.test",
		PersistentContext: true,
	}); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("concurrent open on same profile err = %v, want ErrConflict", err)
	}

	// Persist a cookie and a marker file in atlas's profile, and navigate.
	if err := pwAtlas1.SetCookie(ctx, "atlas_auth", "persisted-atlas-token"); err != nil {
		t.Fatalf("SetCookie(atlas): %v", err)
	}
	markerFile := filepath.Join(atlasDir, "profile-state.txt")
	if err := os.WriteFile(markerFile, []byte("atlas-data"), 0o600); err != nil {
		t.Fatalf("write marker file: %v", err)
	}

	// Meanwhile, bot "scout" in the same account gets its own distinct profile dir and zero atlas cookies.
	scoutSess, err := backend1.Open(ctx, ports.BrowserOpenRequest{
		AccountID:         "acme",
		BotID:             "scout",
		RunID:             "run-scout-1",
		SiteOrigin:        "https://portal.acme.test",
		PersistentContext: true,
	})
	if err != nil {
		t.Fatalf("Open(scout): %v", err)
	}
	pwScout := scoutSess.(*Session)
	if pwScout.ProfileDir() == atlasDir {
		t.Fatalf("scout and atlas shared profile dir %q", atlasDir)
	}
	scoutCookies, err := pwScout.Cookies(ctx)
	if err != nil {
		t.Fatalf("Cookies(scout): %v", err)
	}
	if _, leaked := scoutCookies["atlas_auth"]; leaked {
		t.Fatalf("atlas cookie leaked into scout profile: %v", scoutCookies)
	}

	// Close sessions and simulate process restart + dirty crash artifacts in atlasDir.
	if err := atlasSess1.Close(); err != nil {
		t.Fatalf("Close(atlas1): %v", err)
	}
	if err := scoutSess.Close(); err != nil {
		t.Fatalf("Close(scout): %v", err)
	}
	if err := backend1.Close(); err != nil {
		t.Fatalf("Close(backend1): %v", err)
	}

	// Plant stale Chromium Singleton* files AND a dead-PID hugo-profile.lock.
	singletonFiles := []string{"SingletonLock", "SingletonCookie", "SingletonSocket"}
	for _, name := range singletonFiles {
		if err := os.WriteFile(filepath.Join(atlasDir, name), []byte("stale"), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	staleLockPayload := fmt.Sprintf("pid=%d\nowner=crashed-run\n", 99999999)
	if err := os.WriteFile(filepath.Join(atlasDir, profileLockFile), []byte(staleLockPayload), 0o600); err != nil {
		t.Fatalf("write stale lockfile: %v", err)
	}

	// Restart with a brand-new Backend instance: crash recovery must succeed,
	// remove stale Singleton* files, preserve profile data, and keep atlas_auth cookie.
	backend2 := newBackend()
	t.Cleanup(func() { _ = backend2.Close() })

	atlasSess2, err := backend2.Open(ctx, ports.BrowserOpenRequest{
		AccountID:         "acme",
		BotID:             "atlas",
		RunID:             "run-atlas-2",
		SiteOrigin:        "https://portal.acme.test",
		PersistentContext: true,
	})
	if err != nil {
		t.Fatalf("Open(atlas2 after crash recovery): %v", err)
	}
	t.Cleanup(func() { _ = atlasSess2.Close() })

	for _, name := range singletonFiles {
		if _, err := os.Lstat(filepath.Join(atlasDir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected stale %s to be cleaned on recovery, stat err=%v", name, err)
		}
	}
	gotMarker, err := os.ReadFile(markerFile)
	if err != nil || string(gotMarker) != "atlas-data" {
		t.Fatalf("expected profile data preserved after recovery, got=%q err=%v", string(gotMarker), err)
	}
	atlasCookies2, err := atlasSess2.(*Session).Cookies(ctx)
	if err != nil {
		t.Fatalf("Cookies(atlas2): %v", err)
	}
	if atlasCookies2["atlas_auth"] != "persisted-atlas-token" {
		t.Fatalf("expected atlas_auth cookie to persist across restart, got %v", atlasCookies2)
	}

	// Path traversal & symlink escape attempts must all fail with ErrPathEscape.
	outsideDir := t.TempDir()
	symlinkEscape := filepath.Join(rootDir, "symlink-escape")
	if err := os.Symlink(outsideDir, symlinkEscape); err != nil {
		t.Fatalf("create escape symlink: %v", err)
	}
	crossTenantLink := filepath.Join(rootDir, "evil-acct")
	if err := os.Symlink(filepath.Join(rootDir, "acme"), crossTenantLink); err != nil {
		t.Fatalf("create cross-tenant symlink: %v", err)
	}

	escapeCases := []struct {
		name string
		req  ports.BrowserOpenRequest
	}{
		{
			name: "dotdot_in_bot_id",
			req: ports.BrowserOpenRequest{
				AccountID: "acme", BotID: "../evil", RunID: "run-esc-1",
			},
		},
		{
			name: "dotdot_in_account_id",
			req: ports.BrowserOpenRequest{
				AccountID: "..", BotID: "atlas", RunID: "run-esc-2",
			},
		},
		{
			name: "dotdot_in_profile_dir",
			req: ports.BrowserOpenRequest{
				AccountID: "acme", BotID: "atlas", RunID: "run-esc-3",
				ProfileDir: filepath.Join("..", "outside"),
			},
		},
		{
			name: "absolute_outside_profile_dir",
			req: ports.BrowserOpenRequest{
				AccountID: "acme", BotID: "atlas", RunID: "run-esc-4",
				ProfileDir: outsideDir,
			},
		},
		{
			name: "symlink_to_outside",
			req: ports.BrowserOpenRequest{
				AccountID: "acme", BotID: "atlas", RunID: "run-esc-5",
				ProfileDir: symlinkEscape,
			},
		},
		{
			name: "cross_tenant_parent_symlink",
			req: ports.BrowserOpenRequest{
				AccountID: "evil-acct", BotID: "atlas", RunID: "run-esc-6",
			},
		},
		{
			name: "invalid_remote_context_id",
			req: ports.BrowserOpenRequest{
				AccountID: "acme", BotID: "atlas", RunID: "run-esc-7",
				RemoteContextID: "../other-tenant",
			},
		},
	}

	for _, tc := range escapeCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := backend2.Open(ctx, tc.req)
			if !errors.Is(err, ports.ErrPathEscape) {
				t.Fatalf("%s: err = %v, want ErrPathEscape", tc.name, err)
			}
		})
	}
}

// TestAC3_ConformanceSuiteBothAdapters runs the full shared ports.BrowserBackend
// conformance suite against BOTH Tier 1 (playwright-mcp) and Tier 2
// (playwright-persistent-mcp) adapters backed by hugo-fakes /fake/browser-mcp/playwright.
func TestAC3_ConformanceSuiteBothAdapters(t *testing.T) {
	t.Parallel()
	_, endpoint := newFakePlaywrightServer(t)

	t.Run("tier1_stateless_playwright_mcp", func(t *testing.T) {
		t.Parallel()
		conformance.RunBackendSuite(t, conformance.BackendSuite{
			NewBackend: func(t *testing.T) ports.BrowserBackend {
				t.Helper()
				b, err := NewStatelessBackend(Config{
					EndpointURL: endpoint,
				})
				if err != nil {
					t.Fatalf("NewStatelessBackend: %v", err)
				}
				return b
			},
		})
	})

	t.Run("tier2_persistent_playwright_mcp", func(t *testing.T) {
		t.Parallel()
		conformance.RunBackendSuite(t, conformance.BackendSuite{
			NewBackend: func(t *testing.T) ports.BrowserBackend {
				t.Helper()
				b, err := NewPersistentBackend(Config{
					EndpointURL:    endpoint,
					ProfileRootDir: t.TempDir(),
				})
				if err != nil {
					t.Fatalf("NewPersistentBackend: %v", err)
				}
				return b
			},
		})
	})
}

// TestAC4_StdioTransportFaultsAndLifecycle verifies the real subprocess stdio
// MCP transport (including compact text/YAML tree parsing, --isolated vs
// --user-data-dir flags, clean subprocess exit on Close, and Backend.Close
// reaping active sessions), BROWSER_PLAYWRIGHT_MCP_CMD parsing, SSE streaming,
// and HTTP fault injection (?fault=429, ?fault=captcha LiveView handoff).
func TestAC4_StdioTransportFaultsAndLifecycle(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("stdio_stateless_and_persistent_subprocess", func(t *testing.T) {
		t.Parallel()
		argsFileStateless := filepath.Join(t.TempDir(), "stateless-args.txt")
		argsFilePersistent := filepath.Join(t.TempDir(), "persistent-args.txt")

		helperFactory := func(argsFile string) StdioCommandFunc {
			return func(ctx context.Context, _, _ string, args []string) (*exec.Cmd, error) {
				cmdArgs := append([]string{"-test.run=TestHelperProcess", "--"}, args...)
				cmd := exec.CommandContext(ctx, os.Args[0], cmdArgs...)
				cmd.Env = append(os.Environ(),
					"GO_WANT_HELPER_PROCESS=1",
					"HUGO_TEST_ARGS_FILE="+argsFile,
				)
				return cmd, nil
			}
		}

		statelessBackend, err := NewStatelessBackend(Config{
			Command:        os.Args[0],
			CommandFactory: helperFactory(argsFileStateless),
		})
		if err != nil {
			t.Fatalf("NewStatelessBackend(stdio): %v", err)
		}
		defer func() { _ = statelessBackend.Close() }()

		health, err := statelessBackend.Health(ctx)
		if err != nil || health.State != ports.BrowserHealthHealthy {
			t.Fatalf("stdio Health = %+v err=%v, want healthy", health, err)
		}

		sess, err := statelessBackend.Open(ctx, ports.BrowserOpenRequest{
			AccountID:      "acct-acme",
			BotID:          "bot-atlas",
			RunID:          "run-stdio-1",
			SiteOrigin:     "https://portal.acme.test",
			SnapshotFirst:  true,
			ScreenshotMode: ports.BrowserScreenshotOnDemand,
		})
		if err != nil {
			t.Fatalf("Open(stdio stateless): %v", err)
		}

		page, err := sess.Navigate(ctx, "https://portal.acme.test/login", ports.BrowserNavigateOpts{})
		if err != nil {
			t.Fatalf("Navigate(stdio): %v", err)
		}
		if page.URL != "https://portal.acme.test/login" {
			t.Fatalf("page.URL = %q", page.URL)
		}
		snap, err := sess.Snapshot(ctx, ports.BrowserSnapshotOpts{})
		if err != nil {
			t.Fatalf("Snapshot(stdio): %v", err)
		}
		if !snap.Tainted || len(snap.Nodes) < 3 {
			t.Fatalf("expected parsed YAML a11y nodes from stdio helper, got %+v", snap)
		}
		if snap.Nodes[0].Ref != "e1" || snap.Nodes[1].Ref != "e2" {
			t.Fatalf("unexpected parsed refs: %+v", snap.Nodes)
		}
		if err := sess.Click(ctx, "[e4]", ports.BrowserClickOpts{}); err != nil {
			t.Fatalf("Click(stdio): %v", err)
		}
		if err := sess.Type(ctx, "e2", "owner@acme.test", ports.BrowserTypeOpts{}); err != nil {
			t.Fatalf("Type(stdio): %v", err)
		}
		if err := sess.Select(ctx, "e5", []string{"enterprise"}); err != nil {
			t.Fatalf("Select(stdio): %v", err)
		}
		if err := sess.Press(ctx, "Enter"); err != nil {
			t.Fatalf("Press(stdio): %v", err)
		}
		ext, err := sess.Extract(ctx, ports.BrowserExtractRequest{})
		if err != nil || !ext.Tainted || ext.Text == "" {
			t.Fatalf("Extract(stdio) = %+v err=%v", ext, err)
		}
		shot, err := sess.Screenshot(ctx, ports.BrowserScreenshotOpts{})
		if err != nil || !shot.Tainted || len(shot.Data) == 0 {
			t.Fatalf("Screenshot(stdio) = %+v err=%v", shot, err)
		}
		tabs, err := sess.Tabs(ctx)
		if err != nil || len(tabs) == 0 {
			t.Fatalf("Tabs(stdio) = %+v err=%v", tabs, err)
		}

		// Close backend directly to verify Backend.Close reaps active sessions and subprocesses.
		if err := statelessBackend.Close(); err != nil {
			t.Fatalf("Backend.Close(stdio): %v", err)
		}
		if _, err := sess.Snapshot(ctx, ports.BrowserSnapshotOpts{}); !errors.Is(err, ports.ErrBrowserSessionClosed) {
			t.Fatalf("Snapshot after Backend.Close err = %v, want ErrBrowserSessionClosed", err)
		}

		gotStatelessArgs, err := os.ReadFile(argsFileStateless)
		if err != nil {
			t.Fatalf("read stateless args: %v", err)
		}
		if !strings.Contains(string(gotStatelessArgs), "--isolated") {
			t.Fatalf("expected --isolated in Tier 1 stdio args, got %q", string(gotStatelessArgs))
		}
		if strings.Contains(string(gotStatelessArgs), "--user-data-dir") {
			t.Fatalf("Tier 1 stdio args must not include --user-data-dir, got %q", string(gotStatelessArgs))
		}

		// Tier 2 persistent stdio must pass --user-data-dir=<confined dir> and NOT --isolated.
		profileRoot := t.TempDir()
		persistentBackend, err := NewPersistentBackend(Config{
			Command:        os.Args[0],
			CommandFactory: helperFactory(argsFilePersistent),
			ProfileRootDir: profileRoot,
		})
		if err != nil {
			t.Fatalf("NewPersistentBackend(stdio): %v", err)
		}
		defer func() { _ = persistentBackend.Close() }()

		pSess, err := persistentBackend.Open(ctx, ports.BrowserOpenRequest{
			AccountID:         "acme",
			BotID:             "atlas",
			RunID:             "run-stdio-p1",
			SiteOrigin:        "https://portal.acme.test",
			PersistentContext: true,
		})
		if err != nil {
			t.Fatalf("Open(stdio persistent): %v", err)
		}
		expectedDir := pSess.(*Session).ProfileDir()
		if err := pSess.Close(); err != nil {
			t.Fatalf("Close(stdio persistent): %v", err)
		}

		gotPersistentArgs, err := os.ReadFile(argsFilePersistent)
		if err != nil {
			t.Fatalf("read persistent args: %v", err)
		}
		if !strings.Contains(string(gotPersistentArgs), "--user-data-dir="+expectedDir) {
			t.Fatalf("expected --user-data-dir=%s in Tier 2 stdio args, got %q", expectedDir, string(gotPersistentArgs))
		}
		if strings.Contains(string(gotPersistentArgs), "--isolated") {
			t.Fatalf("Tier 2 stdio args must not include --isolated, got %q", string(gotPersistentArgs))
		}
	})

	t.Run("http_sse_and_fault_injection", func(t *testing.T) {
		t.Parallel()
		_, baseEndpoint := newFakePlaywrightServer(t)

		// SSE streaming mode (?stream=sse).
		sseBackend, err := NewStatelessBackend(Config{
			EndpointURL: baseEndpoint + "?stream=sse",
		})
		if err != nil {
			t.Fatalf("NewStatelessBackend(sse): %v", err)
		}
		defer func() { _ = sseBackend.Close() }()

		sseSess, err := sseBackend.Open(ctx, ports.BrowserOpenRequest{
			AccountID: "acme", BotID: "atlas", RunID: "run-sse",
			SiteOrigin: "https://portal.acme.test",
		})
		if err != nil {
			t.Fatalf("Open(sse): %v", err)
		}
		snap, err := sseSess.Snapshot(ctx, ports.BrowserSnapshotOpts{})
		if err != nil || !snap.Tainted {
			t.Fatalf("Snapshot(sse) = %+v err=%v", snap, err)
		}
		_ = sseSess.Close()

		// HTTP 429 fault injection -> ErrBackendUnavailable & unhealthy probe.
		fault429Backend, err := NewStatelessBackend(Config{
			EndpointURL: baseEndpoint + "?fault=429",
		})
		if err != nil {
			t.Fatalf("NewStatelessBackend(429): %v", err)
		}
		defer func() { _ = fault429Backend.Close() }()

		h429, err := fault429Backend.Health(ctx)
		if err != nil {
			t.Fatalf("Health(429) unexpected error: %v", err)
		}
		if h429.State == ports.BrowserHealthHealthy {
			t.Fatalf("expected non-healthy status on 429 fault, got %+v", h429)
		}
		if _, err := fault429Backend.Open(ctx, ports.BrowserOpenRequest{
			AccountID: "acme", BotID: "atlas", RunID: "run-429",
		}); !errors.Is(err, ports.ErrBackendUnavailable) {
			t.Fatalf("Open(429) err = %v, want ErrBackendUnavailable", err)
		}

		// CAPTCHA challenge fault -> LiveView returns handoff URL & reason.
		captchaBackend, err := NewStatelessBackend(Config{
			EndpointURL: baseEndpoint + "?fault=captcha",
		})
		if err != nil {
			t.Fatalf("NewStatelessBackend(captcha): %v", err)
		}
		defer func() { _ = captchaBackend.Close() }()

		capSess, err := captchaBackend.Open(ctx, ports.BrowserOpenRequest{
			AccountID: "acme", BotID: "atlas", RunID: "run-captcha",
		})
		if err != nil {
			t.Fatalf("Open(captcha): %v", err)
		}
		defer func() { _ = capSess.Close() }()

		if _, err := capSess.Navigate(ctx, "https://portal.acme.test/login", ports.BrowserNavigateOpts{}); err != nil {
			t.Fatalf("Navigate(captcha): %v", err)
		}
		lv, err := capSess.LiveView(ctx)
		if err != nil {
			t.Fatalf("LiveView(captcha): %v", err)
		}
		if lv.Mode == "" || lv.URL == "" {
			t.Fatalf("expected LiveView handoff URL on captcha challenge, got %+v", lv)
		}
	})

	t.Run("command_env_resolution_and_concurrent_sessions", func(t *testing.T) {
		t.Parallel()
		cmdSpec := fmt.Sprintf("%q \"@playwright/mcp@latest\" --headless --viewport-size=1280x720", os.Args[0])
		cmd, args, err := ResolvePlaywrightCommand(cmdSpec)
		if err != nil {
			t.Fatalf("ResolvePlaywrightCommand: %v", err)
		}
		if cmd != os.Args[0] || len(args) != 3 || args[0] != "@playwright/mcp@latest" {
			t.Fatalf("unexpected parsed cmd=%q args=%v", cmd, args)
		}
		if _, _, err := ResolvePlaywrightCommand(`npx "unterminated`); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("unterminated quote err = %v, want ErrInvalidInput", err)
		}
		if _, _, err := ResolvePlaywrightCommand(`definitely-not-a-real-binary-hugo-test-99999`); !errors.Is(err, ports.ErrBackendUnavailable) {
			t.Fatalf("missing binary err = %v, want ErrBackendUnavailable", err)
		}

		// Parallel opens on Tier 1 stateless backend must be race-free.
		_, endpoint := newFakePlaywrightServer(t)
		b, err := NewStatelessBackend(Config{EndpointURL: endpoint})
		if err != nil {
			t.Fatalf("NewStatelessBackend: %v", err)
		}
		defer func() { _ = b.Close() }()

		var wg sync.WaitGroup
		errCh := make(chan error, 8)
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				s, err := b.Open(ctx, ports.BrowserOpenRequest{
					AccountID:  "acme",
					BotID:      "atlas",
					RunID:      "run-par-" + strconv.Itoa(idx),
					SiteOrigin: "https://portal.acme.test",
				})
				if err != nil {
					errCh <- err
					return
				}
				if _, err := s.Navigate(ctx, "https://portal.acme.test/login", ports.BrowserNavigateOpts{}); err != nil {
					errCh <- err
				}
				if _, err := s.Snapshot(ctx, ports.BrowserSnapshotOpts{}); err != nil {
					errCh <- err
				}
				if err := s.Close(); err != nil {
					errCh <- err
				}
			}(i)
		}
		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Fatalf("concurrent Tier 1 session error: %v", err)
		}
	})
}

// TestAC4_EnvPlaywrightMCPCmdResolution verifies BROWSER_PLAYWRIGHT_MCP_CMD env parsing.
func TestAC4_EnvPlaywrightMCPCmdResolution(t *testing.T) {
	t.Setenv(EnvPlaywrightMCPCmd, fmt.Sprintf("%q \"@playwright/mcp@latest\" --headless", os.Args[0]))
	bin, args, err := ResolvePlaywrightCommand("")
	if err != nil {
		t.Fatalf("ResolvePlaywrightCommand(env): %v", err)
	}
	if bin != os.Args[0] || len(args) != 2 || args[0] != "@playwright/mcp@latest" || args[1] != "--headless" {
		t.Fatalf("unexpected env parsed bin=%q args=%v", bin, args)
	}
}

// TestAC4_EnsurePlaywrightMCPScript verifies Deliverable 3
// (scripts/box/ensure-playwright-mcp.sh): executable permissions, --help,
// non-mutating --dry-run and --check, idempotent bootstrap with
// PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1, 0700 profile root enforcement,
// --print-cmd compatibility with ResolvePlaywrightCommand, and input validation.
func TestAC4_EnsurePlaywrightMCPScript(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX bash bootstrap script")
	}
	t.Parallel()

	scriptPath, err := filepath.Abs(filepath.Join("..", "..", "..", "scripts", "box", "ensure-playwright-mcp.sh"))
	if err != nil {
		t.Fatalf("resolve script path: %v", err)
	}
	info, err := os.Stat(scriptPath)
	if err != nil {
		t.Fatalf("stat %s: %v", scriptPath, err)
	}
	if info.Mode()&0o111 == 0 {
		t.Fatalf("%s is not executable (mode=%o)", scriptPath, info.Mode())
	}

	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("mkdir binDir: %v", err)
	}
	npmCountFile := filepath.Join(tmp, "npm-calls.txt")
	npmEnvFile := filepath.Join(tmp, "npm-env.txt")

	// Deterministic offline stubs for node, chromium, and npm.
	writeStub := func(name, body string) string {
		p := filepath.Join(binDir, name)
		if err := os.WriteFile(p, []byte("#!/usr/bin/env bash\nset -euo pipefail\n"+body+"\n"), 0o755); err != nil {
			t.Fatalf("write stub %s: %v", name, err)
		}
		return p
	}
	writeStub("node", `echo "v22.0.0"`)
	chromiumStub := writeStub("chromium", `echo "Chromium stub"`)
	writeStub("npm", fmt.Sprintf(`
echo "call" >> %q
echo "SKIP=${PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD:-}" > %q
prefix=""
while [ $# -gt 0 ]; do
  if [ "$1" = "--prefix" ] && [ $# -ge 2 ]; then
    prefix="$2"
    shift 2
  else
    shift
  fi
done
mkdir -p "${prefix}/node_modules/.bin"
cat > "${prefix}/node_modules/.bin/playwright-mcp" <<'STUB'
#!/usr/bin/env bash
exit 0
STUB
chmod 0755 "${prefix}/node_modules/.bin/playwright-mcp"
`, npmCountFile, npmEnvFile))

	prefixDir := filepath.Join(tmp, "tools", "playwright-mcp")
	profilesDir := filepath.Join(tmp, "browser", "profiles")

	runScript := func(args ...string) (string, error) {
		cmd := exec.Command("bash", append([]string{scriptPath}, args...)...)
		cmd.Env = []string{
			"PATH=" + binDir + ":/usr/bin:/bin",
			"HOME=" + tmp,
			"CHROME_BIN=" + chromiumStub,
		}
		out, runErr := cmd.CombinedOutput()
		return string(out), runErr
	}

	// 1. --help exits 0.
	if out, err := runScript("--help"); err != nil || !strings.Contains(out, "ensure-playwright-mcp.sh") {
		t.Fatalf("--help failed: err=%v out=%s", err, out)
	}

	// 2. --dry-run does not mutate filesystem or invoke npm.
	dryOut, err := runScript("--dry-run", "--prefix", prefixDir, "--profiles-dir", profilesDir)
	if err != nil {
		t.Fatalf("--dry-run failed: err=%v out=%s", err, dryOut)
	}
	if !strings.Contains(dryOut, "mode=dry-run action=npm_install") || !strings.Contains(dryOut, "BROWSER_PLAYWRIGHT_MCP_CMD=") {
		t.Fatalf("unexpected --dry-run output: %s", dryOut)
	}
	if _, err := os.Stat(prefixDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("--dry-run created prefix dir unexpectedly")
	}
	if _, err := os.Stat(profilesDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("--dry-run created profiles dir unexpectedly")
	}
	if _, err := os.Stat(npmCountFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("--dry-run invoked npm unexpectedly")
	}

	// 3. --check fails before bootstrap.
	if out, err := runScript("--check", "--prefix", prefixDir, "--profiles-dir", profilesDir); err == nil {
		t.Fatalf("--check before bootstrap unexpectedly succeeded: %s", out)
	}

	// 4. First run installs @playwright/mcp with PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1 and 0700 profiles dir.
	firstOut, err := runScript("--prefix", prefixDir, "--profiles-dir", profilesDir)
	if err != nil {
		t.Fatalf("first ensure failed: err=%v out=%s", err, firstOut)
	}
	if !strings.Contains(firstOut, "status=installed") {
		t.Fatalf("expected status=installed, got: %s", firstOut)
	}
	profInfo, err := os.Stat(profilesDir)
	if err != nil {
		t.Fatalf("stat profilesDir: %v", err)
	}
	if profInfo.Mode().Perm() != 0o700 {
		t.Fatalf("profilesDir mode = %o, want 0700", profInfo.Mode().Perm())
	}
	envBytes, err := os.ReadFile(npmEnvFile)
	if err != nil || strings.TrimSpace(string(envBytes)) != "SKIP=1" {
		t.Fatalf("expected PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1 during npm install, got %q err=%v", string(envBytes), err)
	}

	// 5. Second run is strictly idempotent and must NOT invoke npm again.
	secondOut, err := runScript("--prefix", prefixDir, "--profiles-dir", profilesDir)
	if err != nil {
		t.Fatalf("second ensure failed: err=%v out=%s", err, secondOut)
	}
	if !strings.Contains(secondOut, "status=already_installed") {
		t.Fatalf("expected status=already_installed on repeat run, got: %s", secondOut)
	}
	callsRaw, err := os.ReadFile(npmCountFile)
	if err != nil {
		t.Fatalf("read npmCountFile: %v", err)
	}
	if lines := strings.Split(strings.TrimSpace(string(callsRaw)), "\n"); len(lines) != 1 {
		t.Fatalf("expected exactly 1 npm install call across 2 runs, got %d (%q)", len(lines), string(callsRaw))
	}

	// 6. --check passes after bootstrap, and --print-cmd output parses cleanly via ResolvePlaywrightCommand.
	checkOut, err := runScript("--check", "--prefix", prefixDir, "--profiles-dir", profilesDir)
	if err != nil || !strings.Contains(checkOut, "status=ready") {
		t.Fatalf("--check after bootstrap failed: err=%v out=%s", err, checkOut)
	}
	cmdOut, err := runScript("--check", "--print-cmd", "--prefix", prefixDir, "--profiles-dir", profilesDir)
	if err != nil {
		t.Fatalf("--check --print-cmd failed: err=%v out=%s", err, cmdOut)
	}
	resolvedBin, resolvedArgs, err := ResolvePlaywrightCommand(strings.TrimSpace(cmdOut))
	if err != nil {
		t.Fatalf("ResolvePlaywrightCommand(%q): %v", strings.TrimSpace(cmdOut), err)
	}
	wantBin := filepath.Join(prefixDir, "node_modules", ".bin", "playwright-mcp")
	if resolvedBin != wantBin || len(resolvedArgs) != 2 || resolvedArgs[0] != "--executable-path" || resolvedArgs[1] != chromiumStub {
		t.Fatalf("unexpected parsed cmd: bin=%q args=%v", resolvedBin, resolvedArgs)
	}

	// 7. --check rejects loosened profile permissions (non-0700).
	if err := os.Chmod(profilesDir, 0o755); err != nil {
		t.Fatalf("chmod 0755: %v", err)
	}
	if out, err := runScript("--check", "--prefix", prefixDir, "--profiles-dir", profilesDir); err == nil {
		t.Fatalf("--check accepted 0755 profiles dir: %s", out)
	}
	// Re-running ensure restores 0700 idempotently.
	if out, err := runScript("--prefix", prefixDir, "--profiles-dir", profilesDir); err != nil {
		t.Fatalf("ensure permission repair failed: err=%v out=%s", err, out)
	}
	if profInfo, err := os.Stat(profilesDir); err != nil || profInfo.Mode().Perm() != 0o700 {
		t.Fatalf("expected ensure to restore 0700 mode, got %o err=%v", profInfo.Mode().Perm(), err)
	}

	// 8. Input validation rejects shell metacharacters in --package and .. traversal in --prefix.
	if out, err := runScript("--dry-run", "--package", "@playwright/mcp;rm -rf /", "--prefix", prefixDir, "--profiles-dir", profilesDir); err == nil {
		t.Fatalf("invalid --package unexpectedly succeeded: %s", out)
	}
	if out, err := runScript("--dry-run", "--prefix", tmp+"/../escape", "--profiles-dir", profilesDir); err == nil {
		t.Fatalf("traversal --prefix unexpectedly succeeded: %s", out)
	}
}

// TestHelperProcess acts as a deterministic in-repo Playwright MCP stdio server
// when spawned by TestAC4_StdioTransportFaultsAndLifecycle with GO_WANT_HELPER_PROCESS=1.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}
	defer os.Exit(0)

	// Record all arguments passed after "--" so the test can assert --isolated / --user-data-dir.
	if argsFile := os.Getenv("HUGO_TEST_ARGS_FILE"); argsFile != "" {
		var passed []string
		for i, a := range os.Args {
			if a == "--" && i+1 < len(os.Args) {
				passed = os.Args[i+1:]
				break
			}
		}
		_ = os.WriteFile(argsFile, []byte(strings.Join(passed, "\n")), 0o600)
	}

	// Minimal 1x1 PNG bytes for screenshot tests.
	tinyPNG, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=")
	tinyPNGB64 := base64.StdEncoding.EncodeToString(tinyPNG)

	currentURL := "about:blank"
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(os.Stdout)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id,omitempty"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params,omitempty"`
		}
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			continue
		}
		// Notifications have no ID and receive no response.
		if len(req.ID) == 0 || string(req.ID) == "null" {
			continue
		}

		writeResult := func(result any) {
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  result,
			})
		}

		switch req.Method {
		case "initialize":
			writeResult(map[string]any{
				"protocolVersion": "2025-03-26",
				"serverInfo":      map[string]any{"name": "playwright-stdio-helper", "version": "1.0.0"},
				"capabilities":    map[string]any{"tools": map[string]any{}},
			})
		case "tools/list":
			writeResult(map[string]any{
				"tools": []map[string]any{
					{"name": "browser_navigate", "description": "Navigate"},
					{"name": "browser_snapshot", "description": "Snapshot"},
					{"name": "browser_click", "description": "Click"},
					{"name": "browser_type", "description": "Type"},
					{"name": "browser_select_option", "description": "Select"},
					{"name": "browser_press_key", "description": "Press"},
					{"name": "browser_take_screenshot", "description": "Screenshot"},
					{"name": "browser_tabs", "description": "Tabs"},
					{"name": "browser_close", "description": "Close"},
				},
			})
		case "tools/call":
			var params struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			}
			_ = json.Unmarshal(req.Params, &params)
			switch params.Name {
			case "browser_navigate":
				if u, ok := params.Arguments["url"].(string); ok && u != "" {
					currentURL = u
				}
				writeResult(map[string]any{
					"content": []map[string]any{
						{"type": "text", "text": helperYAMLTree(currentURL)},
					},
				})
			case "browser_snapshot":
				writeResult(map[string]any{
					"content": []map[string]any{
						{"type": "text", "text": helperYAMLTree(currentURL)},
					},
				})
			case "browser_click", "browser_type", "browser_select_option", "browser_press_key":
				writeResult(map[string]any{
					"content": []map[string]any{
						{"type": "text", "text": `{"ok":true}`},
					},
				})
			case "browser_take_screenshot":
				writeResult(map[string]any{
					"content": []map[string]any{
						{"type": "image", "mimeType": "image/png", "data": tinyPNGB64},
					},
				})
			case "browser_tabs":
				writeResult(map[string]any{
					"content": []map[string]any{
						{"type": "text", "text": fmt.Sprintf(`{"tabs":[{"id":"tab-1","url":%q,"title":"Acme Portal","active":true}]}`, currentURL)},
					},
				})
			case "browser_close":
				writeResult(map[string]any{
					"content": []map[string]any{
						{"type": "text", "text": `{"closed":true}`},
					},
				})
				time.Sleep(5 * time.Millisecond)
				return
			default:
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"error": map[string]any{
						"code":    -32601,
						"message": "unknown tool: " + params.Name,
					},
				})
			}
		default:
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"error": map[string]any{
					"code":    -32601,
					"message": "method not found",
				},
			})
		}
	}
}

func helperYAMLTree(url string) string {
	return strings.Join([]string{
		"- Page URL: " + url,
		"- Page Title: Acme Portal Login",
		"- Page Snapshot:",
		"```yaml",
		"- heading \"Sign in to Acme Portal\" [ref=e1]",
		"- textbox \"Email\" [ref=e2]",
		"- textbox \"Password\" [ref=e3]",
		"- button \"Sign in\" [ref=e4]",
		"- combobox \"Plan\" [ref=e5]",
		"```",
	}, "\n")
}

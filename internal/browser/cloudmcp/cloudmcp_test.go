package cloudmcp_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/hugo-ai/hugo/cmd/hugo-fakes/browsermcp"
	"github.com/hugo-ai/hugo/internal/browser/cloudmcp"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/store/browserbackends"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/browser/conformance"
	browserfake "github.com/hugo-ai/hugo/pkg/ports/browser/fake"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

type recordedCall struct {
	Method  string
	Tool    string
	Args    map[string]any
	Headers http.Header
}

func newRecordingFakeServer(t *testing.T) (*httptest.Server, *[]recordedCall, *sync.Mutex) {
	t.Helper()
	h := browsermcp.NewHandler()
	var mu sync.Mutex
	var calls []recordedCall

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/fake/browser-mcp/") && !strings.Contains(r.URL.Path, "/live-view/") {
			raw, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(raw))

			var rpc struct {
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if json.Unmarshal(raw, &rpc) == nil && rpc.Method != "" {
				rec := recordedCall{
					Method:  rpc.Method,
					Headers: r.Header.Clone(),
				}
				if rpc.Method == "tools/call" {
					var tc struct {
						Name      string         `json:"name"`
						Arguments map[string]any `json:"arguments"`
					}
					if json.Unmarshal(rpc.Params, &tc) == nil {
						rec.Tool = tc.Name
						rec.Args = tc.Arguments
					}
				}
				mu.Lock()
				calls = append(calls, rec)
				mu.Unlock()
			}
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, &calls, &mu
}

type fakeResolver struct {
	addrs map[string][]netip.Addr
	err   error
}

func (f fakeResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	if f.err != nil {
		return nil, f.err
	}
	if list, ok := f.addrs[strings.ToLower(strings.TrimSuffix(host, "."))]; ok {
		return list, nil
	}
	return nil, errors.New("no such host")
}

type stubLatestContextFinder struct {
	mu      sync.RWMutex
	records map[string]browserbackends.BrowserSessionRecord
}

func (f *stubLatestContextFinder) FindLatestContext(ctx context.Context, botID, siteOrigin string) (browserbackends.BrowserSessionRecord, error) {
	acct, _ := ports.AccountFromContext(ctx)
	f.mu.RLock()
	defer f.mu.RUnlock()
	if rec, ok := f.records[acct+"|"+botID+"|"+siteOrigin]; ok {
		return rec, nil
	}
	return browserbackends.BrowserSessionRecord{}, ports.ErrNotFound
}

// TestAC1_BrowserbaseAndKernel_ProxyPersistentContextAndConformance verifies
// AC1: browserbase-mcp and kernel-mcp transmit sticky proxy, proxy country,
// stealth config (solve_captchas=false), and persistent context config, execute
// a11y snapshots/actions with taint propagation, persist remote_context_id
// across sessions, and pass the shared browser conformance suite for all three
// Tier-3 backend kinds.
func TestAC1_BrowserbaseAndKernel_ProxyPersistentContextAndConformance(t *testing.T) {
	srv, calls, callsMu := newRecordingFakeServer(t)

	providers := []struct {
		name       string
		kind       ports.BrowserBackendKind
		path       string
		createTool string
	}{
		{
			name:       "browserbase-mcp",
			kind:       ports.BrowserBackendBrowserbaseMCP,
			path:       "/fake/browser-mcp/browserbase?auth=apikey",
			createTool: "browserbase_session_create",
		},
		{
			name:       "kernel-mcp",
			kind:       ports.BrowserBackendKernelMCP,
			path:       "/fake/browser-mcp/kernel?auth=apikey",
			createTool: "kernel_browser_create",
		},
	}

	secrets := corefakes.NewMemorySecrets(map[string]string{
		"env:BROWSERBASE_API_KEY":    "bb_live_test_key_ac1_0001",
		"env:BROWSERBASE_PROJECT_ID": "proj_acme_001",
		"env:KERNEL_API_KEY":         "kn_live_test_key_ac1_0002",
	})

	for _, tc := range providers {
		t.Run(tc.name, func(t *testing.T) {
			tracker := taint.New()
			backend, err := cloudmcp.New(cloudmcp.Config{
				Kind:                  tc.kind,
				EndpointURL:           srv.URL + tc.path,
				RunsOn:                ports.BrowserRunsOnGateway,
				CredentialSource:      ports.BrowserCredentialPlatformSecret,
				Secrets:               secrets,
				DefaultProxyRegion:    "us-east",
				StealthProfile:        "managed-stealth-v1",
				TaintTracker:          tracker,
				AllowPrivateEndpoints: true,
			})
			if err != nil {
				t.Fatalf("New(%s) failed: %v", tc.kind, err)
			}
			defer backend.Close()

			ctx := ports.WithAccount(context.Background(), "acct_acme")
			openReq := ports.BrowserOpenRequest{
				AccountID:         "acct_acme",
				BotID:             "bot_atlas",
				RunID:             "run_ac1_" + tc.name,
				SiteOrigin:        "https://portal.acme.test",
				PersistentContext: true,
				StickyProxy:       true,
				ProxyCountry:      "US",
				ScreenshotMode:    ports.BrowserScreenshotOnDemand,
			}

			sess1, err := backend.Open(ctx, openReq)
			if err != nil {
				t.Fatalf("Open(1) failed: %v", err)
			}
			ctxID1 := sess1.RemoteContextID()
			if ctxID1 == "" {
				t.Fatalf("expected non-empty RemoteContextID")
			}

			// Verify wire transmission of sticky_proxy, proxy_country, persistent_context, solve_captchas=false.
			callsMu.Lock()
			var createRec *recordedCall
			for i := range *calls {
				if (*calls)[i].Tool == tc.createTool {
					c := (*calls)[i]
					createRec = &c
				}
			}
			callsMu.Unlock()
			if createRec == nil {
				t.Fatalf("expected %s RPC call on wire", tc.createTool)
			}
			if got, _ := createRec.Args["sticky_proxy"].(bool); !got {
				t.Errorf("sticky_proxy=%v, want true", createRec.Args["sticky_proxy"])
			}
			if got, _ := createRec.Args["proxy_country"].(string); got != "US" {
				t.Errorf("proxy_country=%q, want US", got)
			}
			if got, _ := createRec.Args["persistent_context"].(bool); !got {
				t.Errorf("persistent_context=%v, want true", createRec.Args["persistent_context"])
			}
			if got, ok := createRec.Args["solve_captchas"].(bool); !ok || got {
				t.Errorf("solve_captchas=%v (present=%v), want false", createRec.Args["solve_captchas"], ok)
			}
			if tc.kind == ports.BrowserBackendBrowserbaseMCP {
				if got, _ := createRec.Args["project_id"].(string); got != "proj_acme_001" {
					t.Errorf("project_id=%q, want proj_acme_001", got)
				}
			}

			// Execute navigate, snapshot, type, click, select, press, extract, screenshot.
			page, err := sess1.Navigate(ctx, "https://portal.acme.test/login", ports.BrowserNavigateOpts{})
			if err != nil {
				t.Fatalf("Navigate failed: %v", err)
			}
			if page.URL != "https://portal.acme.test/login" {
				t.Errorf("page.URL=%q, want https://portal.acme.test/login", page.URL)
			}
			snap, err := sess1.Snapshot(ctx, ports.BrowserSnapshotOpts{})
			if err != nil {
				t.Fatalf("Snapshot failed: %v", err)
			}
			if !snap.Tainted {
				t.Errorf("expected Tainted=true on Snapshot")
			}
			if tainted, _ := tracker.Tainted(ctx, openReq.RunID); !tainted {
				t.Errorf("expected taint.Tracker to mark run %q tainted after browser read", openReq.RunID)
			}
			recs := tracker.Records(openReq.RunID)
			if len(recs) == 0 || recs[0].BrowserBackend != string(tc.kind) {
				t.Errorf("taint tracker records=%+v, want backend %q", recs, tc.kind)
			}

			if err := sess1.Click(ctx, "e1", ports.BrowserClickOpts{}); err != nil {
				t.Fatalf("Click failed: %v", err)
			}
			if err := sess1.Type(ctx, "e3", "super-secret-pw", ports.BrowserTypeOpts{Secret: true}); err != nil {
				t.Fatalf("Type failed: %v", err)
			}
			if err := sess1.Select(ctx, "e1", []string{"opt1"}); err != nil {
				t.Fatalf("Select failed: %v", err)
			}
			if err := sess1.Press(ctx, "Enter"); err != nil {
				t.Fatalf("Press failed: %v", err)
			}
			ext, err := sess1.Extract(ctx, ports.BrowserExtractRequest{Mode: "text"})
			if err != nil {
				t.Fatalf("Extract failed: %v", err)
			}
			if !ext.Tainted || ext.Text == "" {
				t.Errorf("expected tainted non-empty Extract, got tainted=%v len=%d", ext.Tainted, len(ext.Text))
			}
			shot, err := sess1.Screenshot(ctx, ports.BrowserScreenshotOpts{})
			if err != nil {
				t.Fatalf("Screenshot failed: %v", err)
			}
			if !shot.Tainted || len(shot.Data) == 0 || shot.MIMEType != "image/png" {
				t.Errorf("unexpected screenshot: tainted=%v bytes=%d mime=%q", shot.Tainted, len(shot.Data), shot.MIMEType)
			}

			if err := sess1.Close(); err != nil {
				t.Fatalf("Close(1) failed: %v", err)
			}

			// Re-open for the same (account, bot, origin) and assert remote_context_id persisted.
			sess2, err := backend.Open(ctx, openReq)
			if err != nil {
				t.Fatalf("Open(2) failed: %v", err)
			}
			if sess2.RemoteContextID() != ctxID1 {
				t.Fatalf("expected persistent RemoteContextID %q across sessions, got %q", ctxID1, sess2.RemoteContextID())
			}
			_ = sess2.Close()

			// Ephemeral session must not reuse the persistent context.
			ephemeralReq := openReq
			ephemeralReq.PersistentContext = false
			sess3, err := backend.Open(ctx, ephemeralReq)
			if err != nil {
				t.Fatalf("Open(ephemeral) failed: %v", err)
			}
			if sess3.RemoteContextID() == ctxID1 {
				t.Errorf("expected ephemeral session to allocate a distinct context, got %q", sess3.RemoteContextID())
			}
			_ = sess3.Close()

			// Screenshot disabled policy enforcement.
			noShotReq := openReq
			noShotReq.ScreenshotMode = ports.BrowserScreenshotDisabled
			sess4, err := backend.Open(ctx, noShotReq)
			if err != nil {
				t.Fatalf("Open(noShot) failed: %v", err)
			}
			if _, err := sess4.Screenshot(ctx, ports.BrowserScreenshotOpts{}); !errors.Is(err, ports.ErrScreenshotDisabled) {
				t.Errorf("expected ErrScreenshotDisabled, got %v", err)
			}
			_ = sess4.Close()
		})
	}

	// Verify RepoContextStore retrieves persisted context_id across restarts.
	t.Run("repo-context-store-restart", func(t *testing.T) {
		persistedID := "ctx_persisted_from_db_42"
		finder := &stubLatestContextFinder{
			records: map[string]browserbackends.BrowserSessionRecord{
				"acct_acme|bot_atlas|https://portal.acme.test": {
					RemoteContextID: &persistedID,
				},
			},
		}
		store := cloudmcp.NewRepoContextStore(finder)
		backend, err := cloudmcp.NewBrowserbase(cloudmcp.Config{
			EndpointURL:           srv.URL + "/fake/browser-mcp/browserbase?auth=apikey",
			CredentialSource:      ports.BrowserCredentialPlatformSecret,
			Secrets:               secrets,
			ContextStore:          store,
			AllowPrivateEndpoints: true,
		})
		if err != nil {
			t.Fatalf("NewBrowserbase failed: %v", err)
		}
		defer backend.Close()

		ctx := ports.WithAccount(context.Background(), "acct_acme")
		sess, err := backend.Open(ctx, ports.BrowserOpenRequest{
			AccountID:         "acct_acme",
			BotID:             "bot_atlas",
			SiteOrigin:        "https://portal.acme.test",
			PersistentContext: true,
		})
		if err != nil {
			t.Fatalf("Open failed: %v", err)
		}
		defer sess.Close()
		if sess.RemoteContextID() != "ctx_persisted_from_db_42" {
			t.Fatalf("expected DB-persisted context_id, got %q", sess.RemoteContextID())
		}
	})

	// Run shared browser conformance suite across all three Tier 3 backend kinds.
	t.Run("conformance/browserbase-mcp", func(t *testing.T) {
		conformance.RunBackendSuite(t, conformance.BackendSuite{
			NewBackend: func(t *testing.T) ports.BrowserBackend {
				t.Helper()
				b, err := cloudmcp.NewBrowserbase(cloudmcp.Config{
					EndpointURL:           srv.URL + "/fake/browser-mcp/browserbase?auth=apikey",
					CredentialSource:      ports.BrowserCredentialPlatformSecret,
					Secrets:               secrets,
					AllowPrivateEndpoints: true,
				})
				if err != nil {
					t.Fatalf("NewBrowserbase failed: %v", err)
				}
				return b
			},
		})
	})

	t.Run("conformance/kernel-mcp", func(t *testing.T) {
		conformance.RunBackendSuite(t, conformance.BackendSuite{
			NewBackend: func(t *testing.T) ports.BrowserBackend {
				t.Helper()
				b, err := cloudmcp.NewKernel(cloudmcp.Config{
					EndpointURL:           srv.URL + "/fake/browser-mcp/kernel?auth=apikey",
					CredentialSource:      ports.BrowserCredentialPlatformSecret,
					Secrets:               secrets,
					AllowPrivateEndpoints: true,
				})
				if err != nil {
					t.Fatalf("NewKernel failed: %v", err)
				}
				return b
			},
		})
	})

	t.Run("conformance/custom-mcp-browser", func(t *testing.T) {
		conformance.RunBackendSuite(t, conformance.BackendSuite{
			NewBackend: func(t *testing.T) ports.BrowserBackend {
				t.Helper()
				b, err := cloudmcp.NewCustomMCP(cloudmcp.Config{
					EndpointURL:           srv.URL + "/fake/browser-mcp/playwright",
					CredentialSource:      ports.BrowserCredentialNone,
					AllowPrivateEndpoints: true,
				})
				if err != nil {
					t.Fatalf("NewCustomMCP failed: %v", err)
				}
				return b
			},
		})
	})
}

// TestAC2_CaptchaLiveViewHandoffAndFaults verifies AC2: ?fault=captcha yields a
// valid LiveViewHandoff{Mode: provider_live_view, URL: .../live-view/{token}}
// without exposing API keys, completing Live View resumes with the same
// remote_context_id, and 429/timeout/cancel/SSE faults are handled cleanly.
func TestAC2_CaptchaLiveViewHandoffAndFaults(t *testing.T) {
	srv, _, _ := newRecordingFakeServer(t)

	const bbKey = "bb_secret_key_ac2_never_expose"
	const knKey = "kn_secret_key_ac2_never_expose"
	secrets := corefakes.NewMemorySecrets(map[string]string{
		"env:BROWSERBASE_API_KEY": bbKey,
		"env:KERNEL_API_KEY":      knKey,
	})

	providers := []struct {
		name   string
		kind   ports.BrowserBackendKind
		path   string
		apiKey string
	}{
		{"browserbase-mcp", ports.BrowserBackendBrowserbaseMCP, "/fake/browser-mcp/browserbase", bbKey},
		{"kernel-mcp", ports.BrowserBackendKernelMCP, "/fake/browser-mcp/kernel", knKey},
	}

	for _, tc := range providers {
		t.Run(tc.name+"/captcha-live-view-and-resume", func(t *testing.T) {
			var logBuf bytes.Buffer
			logger := telemetry.NewLogger("cloudmcp-test",
				telemetry.WithLogOutput(&logBuf),
				telemetry.WithLogMinLevel(slog.LevelDebug),
				telemetry.WithDisableOTelLogBridge(),
			)
			backend, err := cloudmcp.New(cloudmcp.Config{
				Kind:                  tc.kind,
				EndpointURL:           srv.URL + tc.path + "?auth=apikey&fault=captcha",
				CredentialSource:      ports.BrowserCredentialPlatformSecret,
				Secrets:               secrets,
				AllowPrivateEndpoints: true,
				Logger:                logger,
			})
			if err != nil {
				t.Fatalf("New(%s) failed: %v", tc.kind, err)
			}
			defer backend.Close()

			ctx := ports.WithAccount(context.Background(), "acct_acme")
			req := ports.BrowserOpenRequest{
				AccountID:         "acct_acme",
				BotID:             "bot_atlas",
				RunID:             "run_captcha_" + tc.name,
				SiteOrigin:        "https://portal.acme.test",
				PersistentContext: true,
				StickyProxy:       true,
				ProxyCountry:      "US",
			}

			sess, err := backend.Open(ctx, req)
			if err != nil {
				t.Fatalf("Open(%s) with captcha fault failed: %v", tc.kind, err)
			}
			defer sess.Close()

			// Navigate hits captcha challenge and returns ErrSignInChallenge without leaking token/key.
			_, navErr := sess.Navigate(ctx, "https://portal.acme.test/login", ports.BrowserNavigateOpts{})
			if !errors.Is(navErr, cloudmcp.ErrSignInChallenge) {
				t.Fatalf("expected ErrSignInChallenge, got %v", navErr)
			}
			if strings.Contains(navErr.Error(), "lv_") || strings.Contains(navErr.Error(), tc.apiKey) {
				t.Fatalf("challenge error leaked token or api key: %q", navErr.Error())
			}

			// Request LiveView handoff.
			lv, err := sess.LiveView(ctx)
			if err != nil {
				t.Fatalf("LiveView failed: %v", err)
			}
			if lv.Mode != ports.LiveViewModeProviderLiveView {
				t.Errorf("LiveView.Mode=%q, want %q", lv.Mode, ports.LiveViewModeProviderLiveView)
			}
			if lv.BackendKind != tc.kind {
				t.Errorf("LiveView.BackendKind=%q, want %q", lv.BackendKind, tc.kind)
			}
			if !strings.Contains(lv.URL, "/live-view/") {
				t.Errorf("LiveView.URL=%q missing /live-view/{token}", lv.URL)
			}
			if strings.Contains(lv.URL, tc.apiKey) {
				t.Errorf("LiveView.URL leaked API key!")
			}
			if lv.ExpiresAt.IsZero() || !lv.ExpiresAt.After(time.Now().Add(-1*time.Minute)) {
				t.Errorf("LiveView.ExpiresAt=%v expected valid future timestamp", lv.ExpiresAt)
			}

			// Logs must never contain the signed Live View URL, token, or API key.
			logs := logBuf.String()
			if strings.Contains(logs, tc.apiKey) {
				t.Errorf("logs leaked API key")
			}
			if strings.Contains(logs, lv.URL) || strings.Contains(logs, "lv_") {
				t.Errorf("logs leaked signed Live View URL or token: %s", logs)
			}

			// Simulate human completing sign-in on the signed Live View page.
			postResp, err := http.Post(lv.URL, "application/x-www-form-urlencoded", strings.NewReader("complete=1"))
			if err != nil {
				t.Fatalf("POST live-view failed: %v", err)
			}
			_ = postResp.Body.Close()
			if postResp.StatusCode != http.StatusOK {
				t.Fatalf("POST live-view status=%d, want 200", postResp.StatusCode)
			}

			// Subsequent navigation on the same persistent context now succeeds.
			page, err := sess.Navigate(ctx, "https://portal.acme.test/dashboard", ports.BrowserNavigateOpts{})
			if err != nil {
				t.Fatalf("Navigate after Live View completion failed: %v", err)
			}
			if page.URL != "https://portal.acme.test/dashboard" {
				t.Errorf("resumed page.URL=%q, want dashboard", page.URL)
			}
			if sess.RemoteContextID() != lv.RemoteContextID {
				t.Errorf("remote_context_id drifted across handoff: %q vs %q", sess.RemoteContextID(), lv.RemoteContextID)
			}
		})

		t.Run(tc.name+"/fault-429", func(t *testing.T) {
			backend, err := cloudmcp.New(cloudmcp.Config{
				Kind:                  tc.kind,
				EndpointURL:           srv.URL + tc.path + "?auth=apikey&fault=429",
				CredentialSource:      ports.BrowserCredentialPlatformSecret,
				Secrets:               secrets,
				AllowPrivateEndpoints: true,
			})
			if err != nil {
				t.Fatalf("New failed: %v", err)
			}
			defer backend.Close()

			_, err = backend.Open(context.Background(), ports.BrowserOpenRequest{
				AccountID: "acct_acme",
				BotID:     "bot_atlas",
			})
			if !errors.Is(err, ports.ErrBackendUnavailable) || !errors.Is(err, cloudmcp.ErrRateLimited) {
				t.Fatalf("expected ErrBackendUnavailable + ErrRateLimited, got %v", err)
			}
			var pErr *cloudmcp.ProviderError
			if !errors.As(err, &pErr) || pErr.StatusCode != http.StatusTooManyRequests || pErr.RetryAfter != time.Second {
				t.Errorf("unexpected ProviderError: %+v", pErr)
			}
		})

		t.Run(tc.name+"/fault-timeout", func(t *testing.T) {
			backend, err := cloudmcp.New(cloudmcp.Config{
				Kind:                  tc.kind,
				EndpointURL:           srv.URL + tc.path + "?auth=apikey&fault=timeout",
				CredentialSource:      ports.BrowserCredentialPlatformSecret,
				Secrets:               secrets,
				RequestTimeout:        150 * time.Millisecond,
				AllowPrivateEndpoints: true,
			})
			if err != nil {
				t.Fatalf("New failed: %v", err)
			}
			defer backend.Close()

			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			_, err = backend.Open(ctx, ports.BrowserOpenRequest{
				AccountID: "acct_acme",
				BotID:     "bot_atlas",
			})
			if !errors.Is(err, ports.ErrBackendUnavailable) || !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("expected ErrBackendUnavailable + DeadlineExceeded, got %v", err)
			}
		})
	}

	// Verify Streamable-HTTP SSE (text/event-stream) response framing and clean cancel close.
	t.Run("sse-framing-and-cancel-cleanup", func(t *testing.T) {
		var closeCalled sync.WaitGroup
		closeCalled.Add(1)
		var sawDelete bool
		var mu sync.Mutex

		sseSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodDelete {
				mu.Lock()
				sawDelete = true
				mu.Unlock()
				w.WriteHeader(http.StatusNoContent)
				return
			}
			raw, _ := io.ReadAll(r.Body)
			var req struct {
				ID     int64           `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			_ = json.Unmarshal(raw, &req)
			if req.Method == "notifications/initialized" {
				w.WriteHeader(http.StatusAccepted)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Mcp-Session-Id", "sess_sse_1")
			var result any
			switch req.Method {
			case "initialize":
				result = map[string]any{
					"protocolVersion": "2025-03-26",
					"hugo": map[string]any{
						"session_id": "sess_sse_1",
						"context_id": "ctx_sse_1",
					},
				}
			case "tools/call":
				var tc struct {
					Name string `json:"name"`
				}
				_ = json.Unmarshal(req.Params, &tc)
				if tc.Name == "browserbase_session_close" {
					closeCalled.Done()
				}
				result = map[string]any{
					"structuredContent": map[string]any{
						"session_id": "sess_sse_1",
						"context_id": "ctx_sse_1",
						"url":        "https://portal.acme.test/sse",
						"title":      "SSE Page",
						"tainted":    true,
					},
				}
			}
			payload, _ := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  result,
			})
			_, _ = w.Write([]byte("event: message\ndata: " + string(payload) + "\n\n"))
		}))
		defer sseSrv.Close()

		backend, err := cloudmcp.NewBrowserbase(cloudmcp.Config{
			EndpointURL:           sseSrv.URL,
			CredentialSource:      ports.BrowserCredentialNone,
			AllowPrivateEndpoints: true,
		})
		if err != nil {
			t.Fatalf("NewBrowserbase failed: %v", err)
		}
		defer backend.Close()

		sess, err := backend.Open(context.Background(), ports.BrowserOpenRequest{
			AccountID: "acct_acme",
			BotID:     "bot_atlas",
		})
		if err != nil {
			t.Fatalf("Open over SSE failed: %v", err)
		}
		page, err := sess.Navigate(context.Background(), "https://portal.acme.test/sse", ports.BrowserNavigateOpts{})
		if err != nil || page.Title != "SSE Page" {
			t.Fatalf("Navigate over SSE failed: page=%+v err=%v", page, err)
		}
		if err := sess.Close(); err != nil {
			t.Fatalf("Close failed: %v", err)
		}
		closeCalled.Wait()
		mu.Lock()
		deleted := sawDelete
		mu.Unlock()
		if !deleted {
			t.Errorf("expected HTTP DELETE Mcp-Session-Id cleanup on Close")
		}
	})
}

// TestAC3_BYOKKMSAndPlatformSecrets_ZeroLeakage verifies AC3: tenant
// KMS-encrypted BYOK credentials (browser_backends.secret_enc) and platform
// ports.Secrets resolve cleanly, tenant AAD isolation is enforced, and zero
// API keys or signed Live View tokens ever appear in errors, logs, or health
// messages.
func TestAC3_BYOKKMSAndPlatformSecrets_ZeroLeakage(t *testing.T) {
	srv, calls, callsMu := newRecordingFakeServer(t)

	kek := bytes.Repeat([]byte{0x42}, 32)
	wrapper, err := browserbackends.NewStaticKMSWrapper(kek)
	if err != nil {
		t.Fatalf("NewStaticKMSWrapper failed: %v", err)
	}
	cipher, err := browserbackends.NewEnvelopeCipher(wrapper)
	if err != nil {
		t.Fatalf("NewEnvelopeCipher failed: %v", err)
	}

	const (
		byokBBKey  = "bb_byok_supersecret_9876543210"
		byokProjID = "proj_tenant_byok_99"
		byokKnKey  = "kn_byok_supersecret_abcdef0123"
		tenantAcct = "acct_tenant_a"
		otherAcct  = "acct_tenant_b"
		bbConfigID = "bcfg_bb_1"
		knConfigID = "bcfg_kn_1"
	)

	byokJSON, _ := json.Marshal(map[string]any{
		"api_key":    byokBBKey,
		"project_id": byokProjID,
	})
	bbCT, err := cipher.Seal(context.Background(), tenantAcct, "browser_backends.secret_enc:"+bbConfigID, byokJSON)
	if err != nil {
		t.Fatalf("Seal(bb) failed: %v", err)
	}
	knCT, err := cipher.Seal(context.Background(), tenantAcct, "browser_backends.secret_enc:"+knConfigID, []byte(byokKnKey))
	if err != nil {
		t.Fatalf("Seal(kn) failed: %v", err)
	}

	repo := browserfake.NewBackendConfigRepo()
	tenantCtx := ports.WithAccount(context.Background(), tenantAcct)
	if err := repo.Put(tenantCtx, ports.BrowserBackendConfig{
		ID:               bbConfigID,
		AccountID:        tenantAcct,
		Name:             "tenant-browserbase",
		Kind:             ports.BrowserBackendBrowserbaseMCP,
		RunsOn:           ports.BrowserRunsOnGateway,
		Enabled:          true,
		CredentialSource: ports.BrowserCredentialBYOK,
	}); err != nil {
		t.Fatalf("repo.Put(bb) failed: %v", err)
	}
	if err := repo.SetEncryptedSecret(tenantCtx, bbConfigID, bbCT); err != nil {
		t.Fatalf("SetEncryptedSecret(bb) failed: %v", err)
	}
	if err := repo.Put(tenantCtx, ports.BrowserBackendConfig{
		ID:               knConfigID,
		AccountID:        tenantAcct,
		Name:             "tenant-kernel",
		Kind:             ports.BrowserBackendKernelMCP,
		RunsOn:           ports.BrowserRunsOnGateway,
		Enabled:          true,
		CredentialSource: ports.BrowserCredentialBYOK,
	}); err != nil {
		t.Fatalf("repo.Put(kn) failed: %v", err)
	}
	if err := repo.SetEncryptedSecret(tenantCtx, knConfigID, knCT); err != nil {
		t.Fatalf("SetEncryptedSecret(kn) failed: %v", err)
	}

	t.Run("byok-kms-browserbase-and-kernel", func(t *testing.T) {
		var logBuf bytes.Buffer
		logger := telemetry.NewLogger("cloudmcp-byok-test",
			telemetry.WithLogOutput(&logBuf),
			telemetry.WithLogMinLevel(slog.LevelDebug),
			telemetry.WithDisableOTelLogBridge(),
		)

		bb, err := cloudmcp.NewBrowserbase(cloudmcp.Config{
			EndpointURL:           srv.URL + "/fake/browser-mcp/browserbase?auth=apikey",
			CredentialSource:      ports.BrowserCredentialBYOK,
			BackendConfigID:       bbConfigID,
			BackendConfigRepo:     repo,
			BYOKCipher:            cipher,
			AllowPrivateEndpoints: true,
			Logger:                logger,
		})
		if err != nil {
			t.Fatalf("NewBrowserbase failed: %v", err)
		}
		defer bb.Close()

		ctx := ports.WithAccount(context.Background(), tenantAcct)
		sess, err := bb.Open(ctx, ports.BrowserOpenRequest{
			AccountID: tenantAcct,
			BotID:     "bot_atlas",
		})
		if err != nil {
			t.Fatalf("Open(byok browserbase) failed: %v", err)
		}
		_ = sess.Close()

		// Confirm X-BB-API-Key & X-BB-Project-Id were transmitted to the provider.
		callsMu.Lock()
		var sawKey, sawProj bool
		for _, c := range *calls {
			if c.Headers.Get("X-BB-API-Key") == byokBBKey {
				sawKey = true
			}
			if c.Headers.Get("X-BB-Project-Id") == byokProjID {
				sawProj = true
			}
		}
		callsMu.Unlock()
		if !sawKey || !sawProj {
			t.Errorf("expected BYOK headers on wire (sawKey=%v, sawProj=%v)", sawKey, sawProj)
		}

		// Cross-tenant account must fail closed (cannot decrypt tenant A's secret).
		otherCtx := ports.WithAccount(context.Background(), otherAcct)
		if _, err := bb.Open(otherCtx, ports.BrowserOpenRequest{AccountID: otherAcct, BotID: "bot_other"}); !errors.Is(err, cloudmcp.ErrCredentialsUnavailable) {
			t.Fatalf("expected ErrCredentialsUnavailable for wrong tenant, got %v", err)
		}

		// Kernel raw BYOK string against ?auth=bearer.
		kn, err := cloudmcp.NewKernel(cloudmcp.Config{
			EndpointURL:           srv.URL + "/fake/browser-mcp/kernel?auth=bearer",
			CredentialSource:      ports.BrowserCredentialBYOK,
			BackendConfigID:       knConfigID,
			BackendConfigRepo:     repo,
			BYOKCipher:            cipher,
			AllowPrivateEndpoints: true,
			Logger:                logger,
		})
		if err != nil {
			t.Fatalf("NewKernel failed: %v", err)
		}
		defer kn.Close()
		kSess, err := kn.Open(ctx, ports.BrowserOpenRequest{AccountID: tenantAcct, BotID: "bot_atlas"})
		if err != nil {
			t.Fatalf("Open(byok kernel) failed: %v", err)
		}
		_ = kSess.Close()

		// Zero BYOK key material in logs.
		logs := logBuf.String()
		for _, forbidden := range []string{byokBBKey, byokKnKey} {
			if strings.Contains(logs, forbidden) {
				t.Fatalf("logs leaked BYOK secret %q", forbidden)
			}
		}
	})

	t.Run("secret-scrubbing-on-hostile-provider-errors", func(t *testing.T) {
		const (
			secretKey   = "bb_live_hostile_echo_secret_XYZ98765"
			signedToken = "lv_signed_secret_token_999888777"
			typedSecret = "MyUltraSecretPassword!42"
		)
		b64Key := base64.StdEncoding.EncodeToString([]byte(secretKey))

		var mode string
		hostileSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch mode {
			case "http401":
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte("invalid key=" + secretKey + " b64=" + b64Key + " url=https://cloud.example/live-view/" + signedToken))
			case "rpcErr":
				w.Header().Set("Content-Type", "application/json")
				raw, _ := io.ReadAll(r.Body)
				var req struct {
					ID     int64  `json:"id"`
					Method string `json:"method"`
				}
				_ = json.Unmarshal(raw, &req)
				if req.Method == "initialize" {
					_ = json.NewEncoder(w).Encode(map[string]any{
						"jsonrpc": "2.0",
						"id":      req.ID,
						"result": map[string]any{
							"protocolVersion": "2025-03-26",
							"hugo":            map[string]any{"session_id": "s1", "context_id": "c1"},
						},
					})
					return
				}
				if req.Method == "notifications/initialized" {
					w.WriteHeader(http.StatusAccepted)
					return
				}
				var tc struct {
					Params struct {
						Name string `json:"name"`
					} `json:"params"`
				}
				_ = json.Unmarshal(raw, &tc)
				if tc.Params.Name == "browserbase_session_create" {
					_ = json.NewEncoder(w).Encode(map[string]any{
						"jsonrpc": "2.0",
						"id":      req.ID,
						"result":  map[string]any{"structuredContent": map[string]any{"session_id": "s1", "context_id": "c1"}},
					})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"error": map[string]any{
						"code":    -32000,
						"message": "provider failed with key " + secretKey + " input " + typedSecret + " token " + signedToken,
					},
				})
			}
		}))
		defer hostileSrv.Close()

		var logBuf bytes.Buffer
		logger := telemetry.NewLogger("scrub-test",
			telemetry.WithLogOutput(&logBuf),
			telemetry.WithLogMinLevel(slog.LevelDebug),
			telemetry.WithDisableOTelLogBridge(),
		)

		secrets := corefakes.NewMemorySecrets(map[string]string{
			"env:BROWSERBASE_API_KEY": secretKey,
		})
		backend, err := cloudmcp.NewBrowserbase(cloudmcp.Config{
			EndpointURL:           hostileSrv.URL,
			CredentialSource:      ports.BrowserCredentialPlatformSecret,
			Secrets:               secrets,
			AllowPrivateEndpoints: true,
			Logger:                logger,
		})
		if err != nil {
			t.Fatalf("NewBrowserbase failed: %v", err)
		}
		defer backend.Close()

		mode = "http401"
		_, err = backend.Open(context.Background(), ports.BrowserOpenRequest{AccountID: "acct_acme", BotID: "bot_atlas"})
		if !errors.Is(err, cloudmcp.ErrAuthFailed) {
			t.Fatalf("expected ErrAuthFailed, got %v", err)
		}
		for _, forbidden := range []string{secretKey, b64Key, signedToken} {
			if strings.Contains(err.Error(), forbidden) {
				t.Fatalf("HTTP 401 error leaked secret %q: %s", forbidden, err.Error())
			}
		}

		// Health check must also scrub secrets.
		health, err := backend.Health(context.Background())
		if err != nil {
			t.Fatalf("Health returned unexpected err: %v", err)
		}
		if health.State != ports.BrowserHealthUnhealthy {
			t.Errorf("Health.State=%q, want unhealthy", health.State)
		}
		for _, forbidden := range []string{secretKey, b64Key, signedToken} {
			if strings.Contains(health.Message, forbidden) {
				t.Fatalf("Health.Message leaked secret %q: %s", forbidden, health.Message)
			}
		}

		// RPC error echoing typed secret + API key + Live View token.
		mode = "rpcErr"
		sess, err := backend.Open(context.Background(), ports.BrowserOpenRequest{AccountID: "acct_acme", BotID: "bot_atlas"})
		if err != nil {
			t.Fatalf("Open(rpcErr) failed: %v", err)
		}
		defer sess.Close()
		typeErr := sess.Type(context.Background(), "e3", typedSecret, ports.BrowserTypeOpts{Secret: true})
		if typeErr == nil {
			t.Fatalf("expected error from hostile provider on Type")
		}
		for _, forbidden := range []string{secretKey, b64Key, signedToken, typedSecret} {
			if strings.Contains(typeErr.Error(), forbidden) {
				t.Fatalf("RPC error leaked %q: %s", forbidden, typeErr.Error())
			}
		}
		if strings.Contains(logBuf.String(), secretKey) || strings.Contains(logBuf.String(), typedSecret) || strings.Contains(logBuf.String(), signedToken) {
			t.Fatalf("logs leaked secret material: %s", logBuf.String())
		}
	})
}

// TestAC4_CustomMCPBrowser_SSRFProtectionAndRemoteCDP verifies AC4:
// custom-mcp-browser blocks RFC 1918, loopback, link-local / cloud metadata
// (169.254.169.254, fd00:ec2::254, metadata.google.internal), obfuscated IPs,
// DNS-rebound private IPs, and cross-origin/private redirects in non-fake mode,
// and supports authenticated remote CDP WebSocket endpoints.
func TestAC4_CustomMCPBrowser_SSRFProtectionAndRemoteCDP(t *testing.T) {
	blockedEndpoints := []string{
		"http://remote.example.com/mcp",             // plaintext http refused in non-private mode
		"ws://remote.example.com/cdp",               // plaintext ws refused in non-private mode
		"https://169.254.169.254/latest/meta-data/", // AWS/GCP/Azure IMDS
		"https://10.0.0.1/mcp",                      // RFC 1918 10/8
		"https://172.16.4.2/mcp",                    // RFC 1918 172.16/12
		"https://192.168.1.50/mcp",                  // RFC 1918 192.168/16
		"https://127.0.0.1:8080/mcp",                // loopback IPv4
		"https://[::1]/mcp",                         // loopback IPv6
		"https://[fd00:ec2::254]/latest/meta-data/", // AWS IPv6 IMDS
		"https://[::ffff:169.254.169.254]/mcp",      // IPv4-mapped IPv6 IMDS
		"https://100.100.100.200/latest/meta-data/", // Alibaba metadata / CGNAT
		"https://2852039166/mcp",                    // decimal 169.254.169.254
		"https://0xa9fea9fe/mcp",                    // hex 169.254.169.254
		"https://0251.0376.0251.0376/mcp",           // octal 169.254.169.254
		"https://localhost/mcp",                     // localhost
		"https://metadata.google.internal/computeMetadata/v1",
		"https://browser.svc.cluster.local/mcp", // .local
		"https://internal-gw.internal/mcp",      // .internal
	}

	for _, ep := range blockedEndpoints {
		t.Run("blocked-literal/"+ep, func(t *testing.T) {
			_, err := cloudmcp.NewCustomMCP(cloudmcp.Config{
				EndpointURL:           ep,
				AllowPrivateEndpoints: false, // non-fake production default
			})
			if !errors.Is(err, cloudmcp.ErrSSRFBlocked) {
				t.Fatalf("NewCustomMCP(%q) error=%v, want ErrSSRFBlocked", ep, err)
			}
		})
	}

	t.Run("embedded-credentials-refused", func(t *testing.T) {
		_, err := cloudmcp.NewCustomMCP(cloudmcp.Config{
			EndpointURL:           "https://user:pass@remote.example.com/mcp",
			AllowPrivateEndpoints: false,
		})
		if !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for embedded URL creds, got %v", err)
		}
	})

	t.Run("dns-resolving-to-metadata-or-rfc1918-blocked", func(t *testing.T) {
		cases := []struct {
			host string
			ip   string
		}{
			{"imds-rebind.example.com", "169.254.169.254"},
			{"rfc1918-rebind.example.com", "10.20.30.40"},
			{"loopback-rebind.example.com", "127.0.0.1"},
			{"ula-rebind.example.com", "fd00:ec2::254"},
		}
		for _, tc := range cases {
			resolver := fakeResolver{
				addrs: map[string][]netip.Addr{
					tc.host: {netip.MustParseAddr(tc.ip)},
				},
			}
			backend, err := cloudmcp.NewCustomMCP(cloudmcp.Config{
				EndpointURL:           "https://" + tc.host + "/mcp",
				CredentialSource:      ports.BrowserCredentialNone,
				AllowPrivateEndpoints: false,
				Resolver:              resolver,
			})
			if err != nil {
				t.Fatalf("NewCustomMCP(%s) unexpected constructor err: %v", tc.host, err)
			}
			_, err = backend.Open(context.Background(), ports.BrowserOpenRequest{
				AccountID: "acct_acme",
				BotID:     "bot_atlas",
			})
			_ = backend.Close()
			if !errors.Is(err, cloudmcp.ErrSSRFBlocked) {
				t.Fatalf("Open(%s -> %s) err=%v, want ErrSSRFBlocked", tc.host, tc.ip, err)
			}
		}
	})

	t.Run("redirect-to-metadata-blocked", func(t *testing.T) {
		redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
		}))
		defer redirSrv.Close()

		backend, err := cloudmcp.NewCustomMCP(cloudmcp.Config{
			EndpointURL:           redirSrv.URL,
			CredentialSource:      ports.BrowserCredentialNone,
			AllowPrivateEndpoints: true, // even with allowPrivate, cross-origin redirects are refused
		})
		if err != nil {
			t.Fatalf("NewCustomMCP failed: %v", err)
		}
		defer backend.Close()

		_, err = backend.Open(context.Background(), ports.BrowserOpenRequest{
			AccountID: "acct_acme",
			BotID:     "bot_atlas",
		})
		if !errors.Is(err, cloudmcp.ErrSSRFBlocked) {
			t.Fatalf("expected ErrSSRFBlocked on cross-origin redirect to metadata IP, got %v", err)
		}
	})

	t.Run("navigation-to-metadata-blocked", func(t *testing.T) {
		srv, _, _ := newRecordingFakeServer(t)
		backend, err := cloudmcp.NewCustomMCP(cloudmcp.Config{
			EndpointURL:           srv.URL + "/fake/browser-mcp/playwright",
			CredentialSource:      ports.BrowserCredentialNone,
			AllowPrivateEndpoints: true,
		})
		if err != nil {
			t.Fatalf("NewCustomMCP failed: %v", err)
		}
		defer backend.Close()

		sess, err := backend.Open(context.Background(), ports.BrowserOpenRequest{AccountID: "acct_acme", BotID: "bot_atlas"})
		if err != nil {
			t.Fatalf("Open failed: %v", err)
		}
		defer sess.Close()

		for _, target := range []string{
			"http://169.254.169.254/latest/meta-data/",
			"http://metadata.google.internal/computeMetadata/v1/",
			"http://[fd00:ec2::254]/latest/meta-data/",
		} {
			if _, err := sess.Navigate(context.Background(), target, ports.BrowserNavigateOpts{}); !errors.Is(err, ports.ErrSiteBlocked) {
				t.Errorf("Navigate(%q) err=%v, want ErrSiteBlocked", target, err)
			}
		}
	})

	t.Run("authenticated-remote-cdp-escape-hatch", func(t *testing.T) {
		const cdpToken = "cdp_bearer_token_test_12345"
		var sawAuth string
		var authMu sync.Mutex

		cdpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authMu.Lock()
			sawAuth = r.Header.Get("Authorization")
			authMu.Unlock()
			if r.Header.Get("Authorization") != "Bearer "+cdpToken {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			hj, ok := w.(http.Hijacker)
			if !ok {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			conn, rw, err := hj.Hijack()
			if err != nil {
				return
			}
			defer conn.Close()

			accept := testWSAccept(r.Header.Get("Sec-WebSocket-Key"))
			_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + accept + "\r\n\r\n")
			_ = rw.Flush()

			for {
				op, payload, err := testReadClientWSFrame(rw.Reader)
				if err != nil || op == 0x8 {
					return
				}
				var req struct {
					ID     int64  `json:"id"`
					Method string `json:"method"`
				}
				if json.Unmarshal(payload, &req) != nil {
					continue
				}
				var res any
				switch req.Method {
				case "Page.navigate":
					res = map[string]any{"frameId": "f1"}
				case "Accessibility.getFullAXTree":
					res = map[string]any{
						"nodes": []map[string]any{
							{"nodeId": "n1", "role": map[string]any{"value": "textbox"}, "name": map[string]any{"value": "Email"}, "value": map[string]any{"value": "owner@acme.test"}},
							{"nodeId": "n2", "role": map[string]any{"value": "textbox"}, "name": map[string]any{"value": "Password"}, "value": map[string]any{"value": "should-be-masked"}},
						},
					}
				case "Runtime.evaluate":
					res = map[string]any{"result": map[string]any{"value": "Remote CDP Page Body"}}
				case "Page.captureScreenshot":
					res = map[string]any{"data": base64.StdEncoding.EncodeToString([]byte("fakepng"))}
				default:
					res = map[string]any{}
				}
				respBytes, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
				_ = testWriteServerWSFrame(conn, 0x1, respBytes)
			}
		}))
		defer cdpSrv.Close()

		wsURL, _ := url.Parse(cdpSrv.URL)
		wsURL.Scheme = "ws"
		wsURL.Path = "/cdp/session-1"

		secrets := corefakes.NewMemorySecrets(map[string]string{"env:CUSTOM_CDP_TOKEN": cdpToken})
		tracker := taint.New()
		backend, err := cloudmcp.NewCustomMCP(cloudmcp.Config{
			EndpointURL:           wsURL.String(),
			CredentialSource:      ports.BrowserCredentialPlatformSecret,
			SecretRef:             "env:CUSTOM_CDP_TOKEN",
			Secrets:               secrets,
			TaintTracker:          tracker,
			AllowPrivateEndpoints: true,
		})
		if err != nil {
			t.Fatalf("NewCustomMCP(ws) failed: %v", err)
		}
		defer backend.Close()

		sess, err := backend.Open(context.Background(), ports.BrowserOpenRequest{
			AccountID: "acct_acme",
			BotID:     "bot_atlas",
			RunID:     "run_remote_cdp",
		})
		if err != nil {
			t.Fatalf("Open(remote cdp) failed: %v", err)
		}
		defer sess.Close()

		if _, err := sess.Navigate(context.Background(), "https://portal.acme.test/app", ports.BrowserNavigateOpts{}); err != nil {
			t.Fatalf("cdp Navigate failed: %v", err)
		}
		snap, err := sess.Snapshot(context.Background(), ports.BrowserSnapshotOpts{})
		if err != nil {
			t.Fatalf("cdp Snapshot failed: %v", err)
		}
		if !snap.Tainted || len(snap.Nodes) != 2 {
			t.Fatalf("unexpected cdp snapshot: tainted=%v nodes=%d", snap.Tainted, len(snap.Nodes))
		}
		if snap.Nodes[1].Value != "" {
			t.Errorf("expected password node masked in cdp snapshot, got %q", snap.Nodes[1].Value)
		}
		if tainted, _ := tracker.Tainted(context.Background(), "run_remote_cdp"); !tainted {
			t.Errorf("expected taint tracker updated for remote CDP run")
		}
		ext, err := sess.Extract(context.Background(), ports.BrowserExtractRequest{})
		if err != nil || !ext.Tainted || ext.Text != "Remote CDP Page Body" {
			t.Fatalf("cdp Extract unexpected: ext=%+v err=%v", ext, err)
		}
		shot, err := sess.Screenshot(context.Background(), ports.BrowserScreenshotOpts{})
		if err != nil || !shot.Tainted || string(shot.Data) != "fakepng" {
			t.Fatalf("cdp Screenshot unexpected: shot=%+v err=%v", shot, err)
		}

		authMu.Lock()
		gotAuth := sawAuth
		authMu.Unlock()
		if gotAuth != "Bearer "+cdpToken {
			t.Errorf("expected Bearer auth header on CDP WS upgrade, got %q", gotAuth)
		}
	})
}

// TestAC5_OTelMetricsAndConcurrency verifies AC5: hugo.tool.calls OTel counter
// is emitted with backend=browserbase-mcp|kernel-mcp|custom-mcp-browser and
// zero entity IDs in metric attributes, and concurrent sessions pass -race.
func TestAC5_OTelMetricsAndConcurrency(t *testing.T) {
	srv, _, _ := newRecordingFakeServer(t)

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() { _ = mp.Shutdown(context.Background()) }()

	secrets := corefakes.NewMemorySecrets(map[string]string{
		"env:BROWSERBASE_API_KEY": "bb_ac5_key_1234",
		"env:KERNEL_API_KEY":      "kn_ac5_key_5678",
	})

	backend, err := cloudmcp.NewBrowserbase(cloudmcp.Config{
		EndpointURL:           srv.URL + "/fake/browser-mcp/browserbase?auth=apikey",
		CredentialSource:      ports.BrowserCredentialPlatformSecret,
		Secrets:               secrets,
		Meter:                 mp.Meter("cloudmcp-test"),
		AllowPrivateEndpoints: true,
	})
	if err != nil {
		t.Fatalf("NewBrowserbase failed: %v", err)
	}
	defer backend.Close()

	var wg sync.WaitGroup
	errCh := make(chan error, 8)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			ctx := ports.WithAccount(context.Background(), "acct_acme")
			sess, err := backend.Open(ctx, ports.BrowserOpenRequest{
				AccountID:         "acct_acme",
				BotID:             "bot_atlas",
				RunID:             "run_concurrent",
				SiteOrigin:        "https://portal.acme.test",
				PersistentContext: true,
			})
			if err != nil {
				errCh <- err
				return
			}
			defer sess.Close()
			if _, err := sess.Navigate(ctx, "https://portal.acme.test/login", ports.BrowserNavigateOpts{}); err != nil {
				errCh <- err
				return
			}
			if _, err := sess.Snapshot(ctx, ports.BrowserSnapshotOpts{}); err != nil {
				errCh <- err
				return
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent session error: %v", err)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect metrics failed: %v", err)
	}
	var foundToolCalls bool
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
				var gotBackend string
				for _, kv := range dp.Attributes.ToSlice() {
					k := string(kv.Key)
					if strings.HasSuffix(k, "_id") {
						t.Errorf("metric attribute %q violates no-IDs-in-metrics invariant", k)
					}
					if kv.Key == attribute.Key("backend") {
						gotBackend = kv.Value.AsString()
					}
				}
				if gotBackend != string(ports.BrowserBackendBrowserbaseMCP) {
					t.Errorf("backend metric attr=%q, want %q", gotBackend, ports.BrowserBackendBrowserbaseMCP)
				}
			}
		}
	}
	if !foundToolCalls {
		t.Fatalf("expected hugo.tool.calls OTel metric to be recorded")
	}
}

func testWSAccept(wsKey string) string {
	sum := sha1.Sum([]byte(wsKey + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	return base64.StdEncoding.EncodeToString(sum[:])
}

func testReadClientWSFrame(r *bufio.Reader) (byte, []byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	op := hdr[0] & 0x0f
	masked := (hdr[1] & 0x80) != 0
	length := uint64(hdr[1] & 0x7f)
	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return 0, nil, err
		}
		length = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return 0, nil, err
		}
		length = binary.BigEndian.Uint64(ext[:])
	}
	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(r, mask[:]); err != nil {
			return 0, nil, err
		}
	}
	payload := make([]byte, length)
	if length > 0 {
		if _, err := io.ReadFull(r, payload); err != nil {
			return 0, nil, err
		}
		if masked {
			for i := range payload {
				payload[i] ^= mask[i%4]
			}
		}
	}
	return op, payload, nil
}

func testWriteServerWSFrame(conn net.Conn, op byte, payload []byte) error {
	hdr := []byte{0x80 | op}
	n := len(payload)
	switch {
	case n < 126:
		hdr = append(hdr, byte(n))
	case n <= 65535:
		hdr = append(hdr, 126, byte(n>>8), byte(n))
	default:
		hdr = append(hdr, 127,
			byte(uint64(n)>>56), byte(uint64(n)>>48), byte(uint64(n)>>40), byte(uint64(n)>>32),
			byte(uint64(n)>>24), byte(uint64(n)>>16), byte(uint64(n)>>8), byte(n))
	}
	if _, err := conn.Write(hdr); err != nil {
		return err
	}
	_, err := conn.Write(payload)
	return err
}

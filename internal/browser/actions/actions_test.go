// Ticket: BRW-ACTIONS
package actions_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/hugo-ai/hugo/cmd/hugo-fakes/browsermcp"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/box/chrome"
	"github.com/hugo-ai/hugo/internal/browser/actions"
	"github.com/hugo-ai/hugo/internal/browser/cloudmcp"
	"github.com/hugo-ai/hugo/internal/browser/devtools"
	"github.com/hugo-ai/hugo/internal/browser/playwright"
	"github.com/hugo-ai/hugo/internal/browser/session"
	"github.com/hugo-ai/hugo/internal/browser/snapshot"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	polengine "github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	browserfake "github.com/hugo-ai/hugo/pkg/ports/browser/fake"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	enginefake "github.com/hugo-ai/hugo/pkg/ports/engine/fake"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

const (
	testAcctAcme = "acct_acme"
	testBotAtlas = "bot_atlas"
	testConvOne  = "conv_brw_actions"
)

var defaultLLMFixesPath = filepath.Join("..", "..", "..", "fixtures", "data", "llm", "default.yaml")

// --- Test Doubles & Helpers ---

type crmFixtureSession struct {
	mu              sync.Mutex
	id              string
	kind            ports.BrowserBackendKind
	currentURL      string
	title           string
	nodes           []ports.BrowserNode
	exportRequested atomic.Int64
	clickCount      atomic.Int64
	typeCount       atomic.Int64
	pressCount      atomic.Int64
	waitCount       atomic.Int64
	closeCount      atomic.Int64
	lastTyped       string
	lastTypedSecret bool
	lastSelected    []string
	lastPressed     string
	lastWaitOpts    ports.BrowserWaitOpts
	lastUpload      ports.BrowserUploadRequest
	lastDownload    ports.BrowserDownloadRequest
	navOverrideURL  string
	navHistory      []string
	clickErr        error
	typeErr         error
	waitErr         error
	onDispatch      func(action string)
}

func newCRMFixtureSession(id string, kind ports.BrowserBackendKind, exportNativeRef string) *crmFixtureSession {
	return &crmFixtureSession{
		id:         id,
		kind:       kind,
		currentURL: "https://hugo.localtest.me/fake/sites/crm",
		title:      "Acme CRM — Leads (25)",
		nodes: []ports.BrowserNode{
			{Ref: "e1", Role: "heading", Name: "CRM Leads (25 active)"},
			{Ref: "e2", Role: "textbox", Name: "Filter leads"},
			{Ref: exportNativeRef, Role: "button", Name: "Export CSV"},
			{Ref: "e4", Role: "combobox", Name: "Stage filter"},
			{Ref: "e6", Role: "button", Name: "Upload CSV"},
		},
	}
}

func (s *crmFixtureSession) ID() string                            { return s.id }
func (s *crmFixtureSession) BackendKind() ports.BrowserBackendKind { return s.kind }
func (s *crmFixtureSession) RemoteSessionID() string               { return "remote-" + s.id }
func (s *crmFixtureSession) RemoteContextID() string               { return "ctx-" + s.id }

func (s *crmFixtureSession) Navigate(_ context.Context, rawURL string, _ ports.BrowserNavigateOpts) (ports.BrowserPageInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.onDispatch != nil {
		s.onDispatch("navigate")
	}
	s.navHistory = append(s.navHistory, rawURL)
	if s.navOverrideURL != "" && rawURL != "about:blank" {
		s.currentURL = s.navOverrideURL
	} else {
		s.currentURL = rawURL
	}
	if strings.Contains(s.currentURL, "/crm") {
		s.title = "Acme CRM — Leads (25)"
	} else {
		s.title = "Navigated Page"
	}
	return ports.BrowserPageInfo{URL: s.currentURL, Title: s.title}, nil
}

func (s *crmFixtureSession) Snapshot(_ context.Context, _ ports.BrowserSnapshotOpts) (ports.BrowserSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return ports.BrowserSnapshot{
		Page:        ports.BrowserPageInfo{URL: s.currentURL, Title: s.title},
		BackendKind: s.kind,
		Tier:        s.kind.DefaultTier(),
		Nodes:       slices.Clone(s.nodes),
		Tainted:     true,
		CapturedAt:  time.Now().UTC(),
	}, nil
}

func (s *crmFixtureSession) Click(_ context.Context, ref string, _ ports.BrowserClickOpts) error {
	s.mu.Lock()
	onDispatch := s.onDispatch
	clickErr := s.clickErr
	nodes := slices.Clone(s.nodes)
	s.mu.Unlock()

	if onDispatch != nil {
		onDispatch("click")
	}
	if clickErr != nil {
		return clickErr
	}
	s.clickCount.Add(1)
	for _, n := range nodes {
		if n.Ref == ref && strings.Contains(strings.ToLower(n.Name), "export") {
			s.exportRequested.Add(1)
		}
	}
	return nil
}

func (s *crmFixtureSession) Type(_ context.Context, _ string, text string, opts ports.BrowserTypeOpts) error {
	s.mu.Lock()
	onDispatch := s.onDispatch
	typeErr := s.typeErr
	s.lastTyped = text
	s.lastTypedSecret = opts.Secret
	s.mu.Unlock()

	if onDispatch != nil {
		onDispatch("type")
	}
	if typeErr != nil {
		return typeErr
	}
	s.typeCount.Add(1)
	return nil
}

func (s *crmFixtureSession) Select(_ context.Context, _ string, values []string) error {
	s.mu.Lock()
	onDispatch := s.onDispatch
	s.lastSelected = slices.Clone(values)
	s.mu.Unlock()
	if onDispatch != nil {
		onDispatch("select")
	}
	return nil
}

func (s *crmFixtureSession) Press(_ context.Context, key string) error {
	s.mu.Lock()
	onDispatch := s.onDispatch
	s.lastPressed = key
	s.mu.Unlock()
	if onDispatch != nil {
		onDispatch("press")
	}
	s.pressCount.Add(1)
	return nil
}

func (s *crmFixtureSession) Extract(_ context.Context, _ ports.BrowserExtractRequest) (ports.BrowserExtractResult, error) {
	return ports.BrowserExtractResult{Tainted: true}, nil
}

func (s *crmFixtureSession) Screenshot(_ context.Context, _ ports.BrowserScreenshotOpts) (ports.BrowserScreenshot, error) {
	return ports.BrowserScreenshot{MIMEType: "image/png", Tainted: true}, nil
}

func (s *crmFixtureSession) Wait(_ context.Context, opts ports.BrowserWaitOpts) error {
	s.mu.Lock()
	onDispatch := s.onDispatch
	waitErr := s.waitErr
	s.lastWaitOpts = opts
	s.mu.Unlock()
	if onDispatch != nil {
		onDispatch("wait")
	}
	s.waitCount.Add(1)
	return waitErr
}

func (s *crmFixtureSession) Tabs(_ context.Context) ([]ports.BrowserTab, error) {
	return []ports.BrowserTab{{ID: "tab-1", URL: s.currentURL, Title: s.title, Active: true}}, nil
}

func (s *crmFixtureSession) Upload(_ context.Context, req ports.BrowserUploadRequest) error {
	s.mu.Lock()
	onDispatch := s.onDispatch
	s.lastUpload = req
	s.mu.Unlock()
	if onDispatch != nil {
		onDispatch("upload")
	}
	return nil
}

func (s *crmFixtureSession) Download(_ context.Context, req ports.BrowserDownloadRequest) (ports.BrowserDownloadResult, error) {
	s.mu.Lock()
	onDispatch := s.onDispatch
	s.lastDownload = req
	s.mu.Unlock()
	if onDispatch != nil {
		onDispatch("download")
	}
	dest := req.DestPath
	if dest == "" {
		dest = "/workspace/downloads/leads.csv"
	}
	return ports.BrowserDownloadResult{
		Filename: "leads.csv",
		Path:     dest,
		Size:     1024,
		MIMEType: "text/csv",
	}, nil
}

func (s *crmFixtureSession) LiveView(_ context.Context) (ports.LiveViewHandoff, error) {
	return ports.LiveViewHandoff{BackendKind: s.kind}, nil
}

func (s *crmFixtureSession) Close() error {
	s.closeCount.Add(1)
	return nil
}

var _ ports.BrowserSession = (*crmFixtureSession)(nil)

type spyPolicy struct {
	mu       sync.Mutex
	inner    ports.Policy
	requests []ports.PolicyRequest
	onDecide func(req ports.PolicyRequest)
}

func (p *spyPolicy) Decide(ctx context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
	p.mu.Lock()
	cloned := req
	if req.Metadata != nil {
		cloned.Metadata = make(map[string]string, len(req.Metadata))
		for k, v := range req.Metadata {
			cloned.Metadata[k] = v
		}
	}
	p.requests = append(p.requests, cloned)
	cb := p.onDecide
	p.mu.Unlock()
	if cb != nil {
		cb(cloned)
	}
	return p.inner.Decide(ctx, req)
}

func (p *spyPolicy) Requests() []ports.PolicyRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.requests)
}

type orderAuditRecorder struct {
	inner   *actions.MemoryAuditRecorder
	onWrite func(entry actions.AuditEntry)
}

func (o *orderAuditRecorder) Record(ctx context.Context, entry actions.AuditEntry) (string, error) {
	id, err := o.inner.Record(ctx, entry)
	if err == nil && o.onWrite != nil {
		o.onWrite(entry)
	}
	return id, err
}

type memScrubber struct {
	mu      sync.Mutex
	secrets []string
}

func (m *memScrubber) Register(secret string) {
	if secret == "" {
		return
	}
	m.mu.Lock()
	m.secrets = append(m.secrets, secret)
	m.mu.Unlock()
}

func (m *memScrubber) ScrubBytes(in []byte) []byte {
	return []byte(m.ScrubString(string(in)))
}

func (m *memScrubber) ScrubString(in string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := in
	for _, s := range m.secrets {
		if s != "" {
			out = strings.ReplaceAll(out, s, "[REDACTED]")
		}
	}
	return out
}

type stubVault struct {
	mu          sync.Mutex
	credentials map[string]ports.ResolvedCredential
	requests    []ports.ResolveCredentialRequest
	resolveFn   func(context.Context, ports.ResolveCredentialRequest) (ports.ResolvedCredential, error)
}

func (v *stubVault) ListMeta(context.Context, ports.ListOpts) (ports.Page[ports.CredentialMeta], error) {
	return ports.Page[ports.CredentialMeta]{}, nil
}
func (v *stubVault) GetMeta(context.Context, string) (ports.CredentialMeta, error) {
	return ports.CredentialMeta{}, ports.ErrNotFound
}
func (v *stubVault) Create(context.Context, ports.CredentialCreateRequest) (ports.CredentialMeta, error) {
	return ports.CredentialMeta{}, nil
}
func (v *stubVault) Rotate(context.Context, ports.CredentialRotateRequest) (ports.CredentialMeta, error) {
	return ports.CredentialMeta{}, nil
}
func (v *stubVault) Revoke(context.Context, string, time.Time) error              { return nil }
func (v *stubVault) SetBotGrants(context.Context, string, []string, string) error { return nil }
func (v *stubVault) ResolveForAction(ctx context.Context, req ports.ResolveCredentialRequest) (ports.ResolvedCredential, error) {
	v.mu.Lock()
	v.requests = append(v.requests, req)
	fn := v.resolveFn
	cred, ok := v.credentials[req.CredentialName]
	v.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	if !ok {
		return ports.ResolvedCredential{}, ports.ErrNotFound
	}
	return cred, nil
}

type memAuditChain struct {
	mu     sync.Mutex
	events []approvals.AuditEvent
}

func (c *memAuditChain) Append(_ context.Context, ev approvals.AuditEvent) (approvals.AuditEvent, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ev.ID == "" {
		ev.ID = fmt.Sprintf("aud_chain_%d", len(c.events)+1)
	}
	c.events = append(c.events, ev)
	return ev, nil
}

func (c *memAuditChain) Verify(_ context.Context, _ string) error { return nil }

func openTestEventLog(t *testing.T, clk ports.Clock) *eventlog.Log {
	t.Helper()
	st, err := app.OpenSQLiteStore(context.Background(), ":memory:", nil)
	if err != nil {
		t.Fatalf("app.OpenSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	lg, err := eventlog.New(context.Background(), st.DB(), eventlog.Config{
		DeviceID: "dev-brw-actions-test",
		Clock:    clk,
		Logger:   slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("eventlog.New: %v", err)
	}
	t.Cleanup(func() { _ = lg.Close() })
	return lg
}

type stubRouter struct {
	decision ports.RouteDecision
	err      error
}

func (r *stubRouter) Resolve(_ context.Context, _ ports.RouteRequest) (ports.RouteDecision, error) {
	if r.err != nil {
		return ports.RouteDecision{}, r.err
	}
	return r.decision, nil
}

func (r *stubRouter) Preview(ctx context.Context, req ports.RouteRequest) (ports.RouteDecision, error) {
	return r.Resolve(ctx, req)
}

func boolPtr(v bool) *bool { return &v }

// TestAC1_ThreeStepFixtureCRMExportEndToEnd verifies AC-1:
// Given the scripted three-step task (`browser_navigate` -> `browser_snapshot` ->
// `browser_click`), when the run executes with the fake engine, then the fixture
// CRM shows the export as requested. Tested both with fixtures/data/llm/default.yaml
// over a router-selected ports.BrowserSession and end-to-end against a real
// HTML fixture CRM in headless Chromium when Chrome is installed.
func TestAC1_ThreeStepFixtureCRMExportEndToEnd(t *testing.T) {
	t.Run("FakeEngineDefaultYAMLThreeStepBrowserSession", func(t *testing.T) {
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 16, 0, 0, 0, time.UTC))
		ctx := ports.WithAccount(context.Background(), testAcctAcme)

		drv, err := enginefake.NewFromFile(defaultLLMFixesPath)
		if err != nil {
			t.Fatalf("enginefake.NewFromFile(%s): %v", defaultLLMFixesPath, err)
		}
		reg := registry.New()
		if err := reg.RegisterDriver("fake", drv); err != nil {
			t.Fatalf("RegisterDriver: %v", err)
		}

		// Fixture CRM exposing Export CSV with native ref "btn-export" matching
		// fixtures/data/llm/default.yaml script `three-step-browser`.
		crmSess := newCRMFixtureSession("sess-crm-ac1", ports.BrowserBackendPlaywrightMCP, "btn-export")
		tracker := taint.New()
		snapSvc := snapshot.NewService(snapshot.Config{Clock: clk, Taint: tracker})
		polSpy := &spyPolicy{inner: polengine.New()}
		auditRec := actions.NewMemoryAuditRecorder()

		router := &stubRouter{
			decision: ports.RouteDecision{
				Tier:           ports.BrowserTierStateless,
				Mode:           ports.BrowserRoutingModeAuto,
				BackendKind:    ports.BrowserBackendPlaywrightMCP,
				RunsOn:         ports.BrowserRunsOnComputer,
				SnapshotFirst:  true,
				ScreenshotMode: ports.BrowserScreenshotOnDemand,
			},
		}

		actSvc := actions.NewService(actions.Config{
			Snapshots:    snapSvc,
			Policy:       polSpy,
			Audit:        auditRec,
			Router:       router,
			TaintTracker: tracker,
			Clock:        clk,
		})

		tools := loop.NewToolRegistry()
		resolveTarget := func(_ context.Context, tc loop.ToolContext) (actions.Target, error) {
			return actions.Target{
				AccountID:      tc.AccountID,
				BotID:          tc.BotID,
				ConversationID: tc.ConversationID,
				RunID:          tc.RunID,
				Origin:         tc.Origin,
				Mode:           ports.PolicyModeFull,
				BrowserID:      crmSess.ID(),
				BrowserSession: crmSess,
			}, nil
		}
		if err := actSvc.RegisterTools(tools, resolveTarget); err != nil {
			t.Fatalf("actSvc.RegisterTools: %v", err)
		}
		// Register browser_snapshot that captures via actSvc.CaptureSnapshot so
		// sanitized PageInfo and native-ref aliases stay in sync.
		if err := tools.Register(
			snapshot.ToolNameSnapshot,
			func(tCtx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
				tgt, rErr := resolveTarget(tCtx, tc)
				if rErr != nil {
					return loop.ToolResult{IsError: true, Content: rErr.Error()}, nil
				}
				snap, sErr := actSvc.CaptureSnapshot(tCtx, tgt, snapshot.Options{
					AccountID: tc.AccountID,
					BotID:     tc.BotID,
					RunID:     tc.RunID,
				})
				if sErr != nil {
					return loop.ToolResult{IsError: true, Content: sErr.Error()}, nil
				}
				return loop.ToolResult{
					Content:   snap.Compact,
					Untrusted: true,
					Source:    string(taint.SourceBrowser),
					Summary:   "Captured CRM snapshot",
				}, nil
			},
			&ports.ToolAnnotations{ReadOnlyHint: true},
			loop.WithClass(loop.ToolClassBuiltin),
			loop.WithUntrusted(string(taint.SourceBrowser)),
			loop.WithActionKind(ports.ActionKindRead),
		); err != nil {
			t.Fatalf("register browser_snapshot: %v", err)
		}

		lg := openTestEventLog(t, clk)
		runner, err := loop.NewRunner(loop.RunnerConfig{
			Events:   lg,
			Tools:    tools,
			Policy:   polengine.New(),
			Audit:    loop.NewMemoryAuditRecorder(),
			Registry: reg,
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("loop.NewRunner: %v", err)
		}

		res, err := runner.Execute(ctx, &loop.Run{
			ID:             "run_brw_ac1",
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			ConversationID: testConvOne,
			Origin:         "person",
			PolicyMode:     ports.PolicyModeFull,
			Models: registry.ModelRoles{
				Main: registry.ModelRef{Engine: "fake", Model: "fake-smart"},
			},
			History: []ports.Message{
				{
					Role:   ports.RoleUser,
					Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "export crm leads"}},
				},
			},
		})
		if err != nil {
			t.Fatalf("runner.Execute: %v", err)
		}
		if res.Status != loop.StatusDone {
			t.Fatalf("run status = %q, want %q", res.Status, loop.StatusDone)
		}
		if got := crmSess.exportRequested.Load(); got != 1 {
			t.Fatalf("fixture CRM exportRequested = %d, want 1", got)
		}
		if got := crmSess.clickCount.Load(); got != 1 {
			t.Fatalf("fixture CRM clickCount = %d, want 1", got)
		}

		// Verify policy received browser_backend, browser_tier, routing_mode, and PageInfo.
		polReqs := polSpy.Requests()
		if len(polReqs) < 2 {
			t.Fatalf("policy requests = %d, want >= 2 (navigate + click)", len(polReqs))
		}
		clickReq := polReqs[len(polReqs)-1]
		if clickReq.Call.Name != actions.ToolBrowserClick {
			t.Fatalf("last policy call = %q, want %q", clickReq.Call.Name, actions.ToolBrowserClick)
		}
		if clickReq.Metadata["browser_backend"] != string(ports.BrowserBackendPlaywrightMCP) {
			t.Fatalf("browser_backend = %q, want %q", clickReq.Metadata["browser_backend"], ports.BrowserBackendPlaywrightMCP)
		}
		if clickReq.Metadata["browser_tier"] != string(ports.BrowserTierStateless) {
			t.Fatalf("browser_tier = %q, want %q", clickReq.Metadata["browser_tier"], ports.BrowserTierStateless)
		}
		if clickReq.Metadata["routing_mode"] != string(ports.BrowserRoutingModeAuto) {
			t.Fatalf("routing_mode = %q, want %q", clickReq.Metadata["routing_mode"], ports.BrowserRoutingModeAuto)
		}
		if clickReq.Metadata["button_label"] != "Export CSV" {
			t.Fatalf("button_label = %q, want %q", clickReq.Metadata["button_label"], "Export CSV")
		}
		if clickReq.Metadata["url_path"] != "/fake/sites/crm" {
			t.Fatalf("url_path = %q, want %q", clickReq.Metadata["url_path"], "/fake/sites/crm")
		}

		// Verify pre-dispatch audit rows were recorded for navigate + click.
		entries := auditRec.Entries()
		if len(entries) != 2 {
			t.Fatalf("audit entries = %d, want 2 (navigate + click)", len(entries))
		}
		if entries[0].ToolName != actions.ToolBrowserNavigate || entries[1].ToolName != actions.ToolBrowserClick {
			t.Fatalf("audit tools = [%s, %s], want [browser_navigate, browser_click]", entries[0].ToolName, entries[1].ToolName)
		}
		tainted, err := tracker.Tainted(ctx, "run_brw_ac1")
		if err != nil || !tainted {
			t.Fatalf("run taint = (%v, %v), want (true, nil)", tainted, err)
		}
	})

	// Real headless Chromium end-to-end verification of the scripted three-step
	// CRM export task plus type, select, press, and wait.
	if chromeBin, err := chrome.ResolveChromeBinary(""); err == nil {
		t.Run("RealHeadlessChromiumFixtureCRMThreeStepTask", func(t *testing.T) {
			realCtx, cancel := context.WithTimeout(ports.WithAccount(context.Background(), testAcctAcme), 45*time.Second)
			defer cancel()

			var exportCount atomic.Int64
			mux := http.NewServeMux()
			mux.HandleFunc("/fake/sites/crm", func(w http.ResponseWriter, _ *http.Request) {
				var rows strings.Builder
				for i := 1; i <= 25; i++ {
					fmt.Fprintf(&rows, "<tr><td>%d</td><td>Lead %02d</td></tr>", i, i)
				}
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				fmt.Fprintf(w, `<!doctype html>
<html><head><title>Acme CRM — Leads (25)</title></head>
<body>
  <main>
    <h1>CRM Leads (25 active)</h1>
    <label for="filter">Filter leads</label>
    <input id="filter" name="filter" type="text" placeholder="Filter leads" />
    <label for="stage">Stage</label>
    <select id="stage" name="stage"><option value="all">All</option><option value="qualified">Qualified</option></select>
    <button id="export-btn" type="button" onclick="fetch('/fake/sites/crm/export', {method:'POST'}).then(()=>{document.getElementById('status').textContent='Export requested';})">Export CSV</button>
    <div id="status">Ready</div>
    <table><tbody>%s</tbody></table>
  </main>
</body></html>`, rows.String())
			})
			mux.HandleFunc("/fake/sites/crm/export", func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost {
					exportCount.Add(1)
				}
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, `{"ok":true,"exported":25}`)
			})
			site := httptest.NewServer(mux)
			defer site.Close()

			chromeMgr, err := chrome.NewManager(chrome.Config{
				HomeDir:    t.TempDir(),
				ComputerID: "comp-actions-ac1-real",
				ChromeBin:  chromeBin,
			})
			if err != nil {
				t.Fatalf("chrome.NewManager: %v", err)
			}
			defer func() { _ = chromeMgr.Close() }()

			sessMgr, err := session.NewManager(session.Config{
				BoxDialer: session.BoxDialerFromBrowser(chromeMgr),
			})
			if err != nil {
				t.Fatalf("session.NewManager: %v", err)
			}
			defer func() { _ = sessMgr.Close() }()

			realSess, err := sessMgr.Open(realCtx, session.OpenRequest{
				AccountID:  testAcctAcme,
				BotID:      testBotAtlas,
				RunID:      "run-actions-real-ac1",
				ComputerID: "comp-actions-ac1-real",
				Headless:   true,
			})
			if err != nil {
				t.Fatalf("session.Open: %v", err)
			}
			defer func() { _ = realSess.Close() }()

			clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 16, 5, 0, 0, time.UTC))
			auditRec := actions.NewMemoryAuditRecorder()
			actSvc := actions.NewService(actions.Config{
				Snapshots: snapshot.NewService(snapshot.Config{Clock: clk}),
				Policy:    polengine.New(),
				Audit:     auditRec,
				Clock:     clk,
			})

			tgt := actions.Target{
				AccountID:  testAcctAcme,
				BotID:      testBotAtlas,
				RunID:      "run-actions-real-ac1",
				Origin:     "person",
				Mode:       ports.PolicyModeFull,
				BrowserID:  realSess.ID(),
				CDPSession: realSess,
			}

			// Step 1: Navigate to fixture CRM.
			navRes, err := actSvc.Navigate(realCtx, tgt, actions.NavigateRequest{
				URL: site.URL + "/fake/sites/crm",
			})
			if err != nil {
				t.Fatalf("Navigate: %v", err)
			}
			if !navRes.OK || navRes.RefHint == "" {
				t.Fatalf("Navigate result = %+v, want OK with non-empty RefHint", navRes)
			}

			// Step 2: Snapshot the live DOM.
			snap, err := actSvc.CaptureSnapshot(realCtx, tgt, snapshot.Options{
				AccountID: testAcctAcme,
				BotID:     testBotAtlas,
				RunID:     "run-actions-real-ac1",
			})
			if err != nil {
				t.Fatalf("CaptureSnapshot: %v", err)
			}
			exportNode, ok := snap.FindByRoleAndName("button", "Export CSV")
			if !ok || exportNode.Ref == "" {
				t.Fatalf("Export CSV button not found in real Chrome snapshot:\n%s", snap.Compact)
			}
			filterNode, ok := snap.FindByRoleAndName("textbox", "Filter leads")
			if !ok || filterNode.Ref == "" {
				t.Fatalf("Filter leads textbox not found in real Chrome snapshot:\n%s", snap.Compact)
			}
			stageNode, ok := snap.FindByRoleAndName("combobox", "Stage")
			if !ok || stageNode.Ref == "" {
				t.Fatalf("Stage combobox not found in real Chrome snapshot:\n%s", snap.Compact)
			}

			// Exercise type, select, press, click, and wait on real Chromium!
			if typeRes, err := actSvc.Type(realCtx, tgt, actions.TypeRequest{
				Ref:        filterNode.Ref,
				Text:       "Globex",
				ClearFirst: true,
			}); err != nil || !typeRes.OK || typeRes.RefHint == "" {
				t.Fatalf("Type(Filter leads) = (%+v, %v), want OK with RefHint", typeRes, err)
			}
			if selRes, err := actSvc.Select(realCtx, tgt, actions.SelectRequest{
				Ref:   stageNode.Ref,
				Value: "qualified",
			}); err != nil || !selRes.OK || selRes.RefHint == "" {
				t.Fatalf("Select(Stage) = (%+v, %v), want OK with RefHint", selRes, err)
			}
			if pressRes, err := actSvc.Press(realCtx, tgt, actions.PressRequest{
				Key: "Tab",
			}); err != nil || !pressRes.OK || pressRes.RefHint == "" {
				t.Fatalf("Press(Tab) = (%+v, %v), want OK with RefHint", pressRes, err)
			}

			// Step 3: Click Export CSV via real mouse input events!
			if clickRes, err := actSvc.Click(realCtx, tgt, actions.ClickRequest{
				Ref: exportNode.Ref,
			}); err != nil || !clickRes.OK || clickRes.RefHint == "" {
				t.Fatalf("Click(Export CSV) = (%+v, %v), want OK with RefHint", clickRes, err)
			}
			if waitRes, err := actSvc.Wait(realCtx, tgt, actions.WaitRequest{
				Text:    "Export requested",
				Timeout: 5 * time.Second,
			}); err != nil || !waitRes.OK {
				t.Fatalf("Wait(Export requested) = (%+v, %v), want OK", waitRes, err)
			}
			if got := exportCount.Load(); got != 1 {
				t.Fatalf("fixture CRM POST /fake/sites/crm/export count = %d, want 1", got)
			}
		})
	}
}

// TestAC2_StaleRefReturnsStaleRefAndPerformsNoClick verifies AC-2:
// Given a stale ref, when clicked, then the tool returns `stale_ref` and
// performs no click. Covers navigation invalidation, DOM removal, unknown refs,
// loop tool handler output, backend ErrUnknownElementRef, and stale refs on
// type/select/upload.
func TestAC2_StaleRefReturnsStaleRefAndPerformsNoClick(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 16, 15, 0, 0, time.UTC))

	crmSess := newCRMFixtureSession("sess-stale-ac2", ports.BrowserBackendPlaywrightMCP, "e3")
	snapSvc := snapshot.NewService(snapshot.Config{Clock: clk})
	auditRec := actions.NewMemoryAuditRecorder()
	actSvc := actions.NewService(actions.Config{
		Snapshots: snapSvc,
		Policy:    polengine.New(),
		Audit:     auditRec,
		Clock:     clk,
	})

	tgt := actions.Target{
		AccountID:      testAcctAcme,
		BotID:          testBotAtlas,
		RunID:          "run_brw_ac2",
		Origin:         "person",
		Mode:           ports.PolicyModeFull,
		BrowserID:      crmSess.ID(),
		BrowserSession: crmSess,
	}

	// Capture snapshot so Export CSV gets a live canonical ref.
	snap1, err := actSvc.CaptureSnapshot(ctx, tgt, snapshot.Options{
		AccountID: testAcctAcme,
		BotID:     testBotAtlas,
		RunID:     "run_brw_ac2",
	})
	if err != nil {
		t.Fatalf("CaptureSnapshot: %v", err)
	}
	exportNode, ok := snap1.FindByRoleAndName("button", "Export CSV")
	if !ok || exportNode.Ref == "" {
		t.Fatalf("Export CSV missing in snapshot")
	}

	// 1. Navigate away -> all prior refs become stale.
	if _, err := actSvc.Navigate(ctx, tgt, actions.NavigateRequest{
		URL: "https://hugo.localtest.me/fake/sites/crm/other",
	}); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	_, err = actSvc.Click(ctx, tgt, actions.ClickRequest{Ref: exportNode.Ref})
	if err == nil {
		t.Fatalf("Click(stale ref after navigate) unexpectedly succeeded")
	}
	var staleErr *snapshot.StaleRefError
	if !errors.As(err, &staleErr) || staleErr.Code != snapshot.StaleRefCode {
		t.Fatalf("Click(stale ref) error = %T %v, want *snapshot.StaleRefError with code %q", err, err, snapshot.StaleRefCode)
	}
	if !errors.Is(err, snapshot.ErrStaleRef) || !errors.Is(err, ports.ErrUnknownElementRef) {
		t.Fatalf("Click(stale ref) error %v must wrap ErrStaleRef and ErrUnknownElementRef", err)
	}
	if got := crmSess.clickCount.Load(); got != 0 {
		t.Fatalf("clickCount after stale ref click = %d, want 0", got)
	}

	// 2. Register with loop.ToolRegistry and invoke browser_click on the stale ref.
	tools := loop.NewToolRegistry()
	if err := actSvc.RegisterTools(tools, func(context.Context, loop.ToolContext) (actions.Target, error) {
		return tgt, nil
	}); err != nil {
		t.Fatalf("RegisterTools: %v", err)
	}
	toolRes, dispErr := tools.Dispatch(ctx, loop.ToolContext{
		AccountID: testAcctAcme,
		BotID:     testBotAtlas,
		RunID:     "run_brw_ac2",
		Origin:    "person",
		Call: ports.ToolCall{
			ID:        "call_stale_1",
			Name:      actions.ToolBrowserClick,
			Arguments: json.RawMessage(fmt.Sprintf(`{"ref":%q}`, exportNode.Ref)),
		},
	})
	if dispErr != nil {
		t.Fatalf("tools.Dispatch returned fatal error %v, want structured stale_ref tool error", dispErr)
	}
	if !toolRes.IsError || !strings.Contains(toolRes.Content, `"stale_ref"`) {
		t.Fatalf("tool result = %+v, want IsError=true containing stale_ref", toolRes)
	}
	if got := crmSess.clickCount.Load(); got != 0 {
		t.Fatalf("clickCount after loop stale ref click = %d, want 0", got)
	}

	// 3. DOM removal between snapshots -> removed button ref becomes stale.
	snap2, err := actSvc.CaptureSnapshot(ctx, tgt, snapshot.Options{})
	if err != nil {
		t.Fatalf("CaptureSnapshot #2: %v", err)
	}
	exp2, ok := snap2.FindByRoleAndName("button", "Export CSV")
	if !ok {
		t.Fatalf("Export CSV missing in snap2")
	}
	crmSess.mu.Lock()
	crmSess.nodes = []ports.BrowserNode{{Ref: "e1", Role: "heading", Name: "Empty CRM"}}
	crmSess.mu.Unlock()
	if _, err := actSvc.CaptureSnapshot(ctx, tgt, snapshot.Options{}); err != nil {
		t.Fatalf("CaptureSnapshot #3: %v", err)
	}
	if _, err := actSvc.Click(ctx, tgt, actions.ClickRequest{Ref: exp2.Ref}); !snapshot.IsStaleRef(err) {
		t.Fatalf("Click(removed DOM node) err = %v, want stale_ref", err)
	}
	if got := crmSess.clickCount.Load(); got != 0 {
		t.Fatalf("clickCount after removed-node click = %d, want 0", got)
	}

	// 4. Never-issued ref and malformed ref on Click, Type, Select, and Upload.
	for _, badRef := range []string{"e999", "not-a-ref"} {
		if _, err := actSvc.Click(ctx, tgt, actions.ClickRequest{Ref: badRef}); !snapshot.IsStaleRef(err) {
			t.Fatalf("Click(%q) err = %v, want stale_ref", badRef, err)
		}
		if _, err := actSvc.Type(ctx, tgt, actions.TypeRequest{Ref: badRef, Text: "abc"}); !snapshot.IsStaleRef(err) {
			t.Fatalf("Type(%q) err = %v, want stale_ref", badRef, err)
		}
		if _, err := actSvc.Select(ctx, tgt, actions.SelectRequest{Ref: badRef, Value: "x"}); !snapshot.IsStaleRef(err) {
			t.Fatalf("Select(%q) err = %v, want stale_ref", badRef, err)
		}
		if _, err := actSvc.Upload(ctx, tgt, actions.UploadRequest{Ref: badRef, Paths: []string{"/workspace/a.csv"}}); !snapshot.IsStaleRef(err) {
			t.Fatalf("Upload(%q) err = %v, want stale_ref", badRef, err)
		}
	}
	if crmSess.clickCount.Load() != 0 || crmSess.typeCount.Load() != 0 {
		t.Fatalf("expected 0 clicks and 0 types on stale refs, got clicks=%d types=%d", crmSess.clickCount.Load(), crmSess.typeCount.Load())
	}

	// 5. Backend concurrent DOM mutation returning ports.ErrUnknownElementRef -> normalized to stale_ref.
	crmSess.mu.Lock()
	crmSess.nodes = []ports.BrowserNode{{Ref: "e10", Role: "button", Name: "Export CSV"}}
	crmSess.clickErr = ports.ErrUnknownElementRef
	crmSess.mu.Unlock()
	snap4, err := actSvc.CaptureSnapshot(ctx, tgt, snapshot.Options{})
	if err != nil {
		t.Fatalf("CaptureSnapshot #4: %v", err)
	}
	exp4, _ := snap4.FindByRoleAndName("button", "Export CSV")
	_, err = actSvc.Click(ctx, tgt, actions.ClickRequest{Ref: exp4.Ref})
	if !errors.As(err, &staleErr) || staleErr.Code != snapshot.StaleRefCode {
		t.Fatalf("backend ErrUnknownElementRef normalized err = %v, want stale_ref", err)
	}
}

// TestAC3_CR007MultiBackendRoutingPolicyFailClosedAuditFirstAndSecrets verifies
// AC-3 + CR-007 overlay acceptance criteria:
//  1. Live hugo-fakes Browser MCP backends (`playwright-mcp`, `chrome-devtools-mcp`,
//     `browserbase-mcp`) + router-selected `ports.BrowserSession` for click, type,
//     select, press, wait, upload, and download — asserting policy.Decide receives
//     `browser_backend`, `browser_tier`, and `routing_mode`, writes the audit row
//     FIRST, and dispatches cleanly.
//  2. Fail-closed Policy==nil, Audit==nil, Audit failure, Policy Deny, Ask/Approval,
//     sensitive-site blocklist, and local_only host-offline refusal.
//  3. PageInfo classification into internal/policy/kinds + query stripping.
//  4. Daemon-side `{secret: name}` / `keychain:` / `vault:` resolution with zero
//     secret leakage in policy, audit, logs, results, or errors.
//  5. Tool registration, PolicyAuditAdapter hash chain, and -race concurrency.
func TestAC3_CR007MultiBackendRoutingPolicyFailClosedAuditFirstAndSecrets(t *testing.T) {
	t.Run("CR007LiveHugoFakesPlaywrightDevToolsBrowserbaseAndRouter", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 16, 30, 0, 0, time.UTC))

		// Mount real cmd/hugo-fakes/browsermcp HTTP doubles + loopback DevTools double.
		mcpHandler := browsermcp.NewHandlerWithConfig(browsermcp.Config{MountPrefix: "/fake/browser-mcp"})
		mcpSrv := httptest.NewServer(http.StripPrefix("/fake/browser-mcp", mcpHandler))
		defer mcpSrv.Close()

		dtSrv, err := browsermcp.NewLoopbackDevToolsServer(browsermcp.Config{MountPrefix: "/fake/browser-mcp"})
		if err != nil {
			t.Fatalf("NewLoopbackDevToolsServer: %v", err)
		}
		defer func() { _ = dtSrv.Close() }()

		// 1. playwright-mcp (Tier 1)
		pwBackend, err := playwright.NewStatelessBackend(playwright.Config{
			EndpointURL: mcpSrv.URL + "/fake/browser-mcp/playwright",
		})
		if err != nil {
			t.Fatalf("playwright.NewStatelessBackend: %v", err)
		}
		defer func() { _ = pwBackend.Close() }()

		// 2. chrome-devtools-mcp (Tier 2 local loopback)
		dtBackend := devtools.New(devtools.Config{
			OrgEnabled:  true,
			DeviceOptIn: boolPtr(true),
			EndpointURL: dtSrv.URL(),
		})
		defer func() { _ = dtBackend.Close() }()

		// 3. browserbase-mcp (Tier 3 cloud stealth)
		secStore := fakes.NewMemorySecrets()
		if err := secStore.Put(ctx, "env:BROWSERBASE_API_KEY", "fake-browserbase-key"); err != nil {
			t.Fatalf("secrets.Put: %v", err)
		}
		bbBackend, err := cloudmcp.New(cloudmcp.Config{
			Kind:                  ports.BrowserBackendBrowserbaseMCP,
			EndpointURL:           mcpSrv.URL + "/fake/browser-mcp/browserbase",
			RunsOn:                ports.BrowserRunsOnGateway,
			CredentialSource:      ports.BrowserCredentialPlatformSecret,
			Secrets:               secStore,
			DefaultProxyRegion:    "us-east",
			StealthProfile:        "managed-stealth-v1",
			AllowPrivateEndpoints: true,
		})
		if err != nil {
			t.Fatalf("cloudmcp.New(browserbase): %v", err)
		}
		defer func() { _ = bbBackend.Close() }()

		type backendCase struct {
			name        string
			kind        ports.BrowserBackendKind
			tier        ports.BrowserTier
			routingMode ports.BrowserRoutingMode
			openSession func(t *testing.T) ports.BrowserSession
			targetURL   string
		}
		cases := []backendCase{
			{
				name:        "playwright-mcp",
				kind:        ports.BrowserBackendPlaywrightMCP,
				tier:        ports.BrowserTierStateless,
				routingMode: ports.BrowserRoutingModeCloudStateless,
				targetURL:   "https://hugo.localtest.me/fake/sites/crm",
				openSession: func(t *testing.T) ports.BrowserSession {
					t.Helper()
					s, err := pwBackend.Open(ctx, ports.BrowserOpenRequest{
						AccountID: testAcctAcme,
						BotID:     testBotAtlas,
						RunID:     "run-pw-1",
					})
					if err != nil {
						t.Fatalf("playwright Open: %v", err)
					}
					t.Cleanup(func() { _ = s.Close() })
					return s
				},
			},
			{
				name:        "chrome-devtools-mcp",
				kind:        ports.BrowserBackendChromeDevToolsMCP,
				tier:        ports.BrowserTierLocalPortal,
				routingMode: ports.BrowserRoutingModeLocalOnly,
				targetURL:   "https://portal.corp.acme.test/dashboard",
				openSession: func(t *testing.T) ports.BrowserSession {
					t.Helper()
					s, err := dtBackend.Open(ctx, ports.BrowserOpenRequest{
						AccountID:         testAcctAcme,
						BotID:             testBotAtlas,
						RunID:             "run-dt-1",
						EndpointURL:       dtSrv.URL(),
						SiteOrigin:        "https://portal.corp.acme.test",
						OriginAllowlist:   []string{"https://portal.corp.acme.test"},
						TabAllowlist:      []string{"tab-portal-allowlisted"},
						LocalOptInEnabled: true,
					})
					if err != nil {
						t.Fatalf("devtools Open: %v", err)
					}
					t.Cleanup(func() { _ = s.Close() })
					return s
				},
			},
			{
				name:        "browserbase-mcp",
				kind:        ports.BrowserBackendBrowserbaseMCP,
				tier:        ports.BrowserTierCloudStealth,
				routingMode: ports.BrowserRoutingModeCloudStealth,
				targetURL:   "https://hugo.localtest.me/fake/sites/crm",
				openSession: func(t *testing.T) ports.BrowserSession {
					t.Helper()
					s, err := bbBackend.Open(ctx, ports.BrowserOpenRequest{
						AccountID: testAcctAcme,
						BotID:     testBotAtlas,
						RunID:     "run-bb-1",
					})
					if err != nil {
						t.Fatalf("browserbase Open: %v", err)
					}
					t.Cleanup(func() { _ = s.Close() })
					return s
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				sess := tc.openSession(t)

				var orderMu sync.Mutex
				var order []string
				recordEvent := func(ev string) {
					orderMu.Lock()
					order = append(order, ev)
					orderMu.Unlock()
				}

				polSpy := &spyPolicy{
					inner: polengine.New(),
					onDecide: func(req ports.PolicyRequest) {
						recordEvent("policy:" + req.Call.Name)
					},
				}
				memAudit := actions.NewMemoryAuditRecorder()
				ordAudit := &orderAuditRecorder{
					inner: memAudit,
					onWrite: func(entry actions.AuditEntry) {
						recordEvent("audit:" + entry.ToolName)
					},
				}

				router := &stubRouter{
					decision: ports.RouteDecision{
						Tier:           tc.tier,
						Mode:           tc.routingMode,
						BackendKind:    tc.kind,
						RunsOn:         tc.kind.DefaultRunsOn(),
						SnapshotFirst:  true,
						ScreenshotMode: ports.BrowserScreenshotOnDemand,
					},
				}

				actSvc := actions.NewService(actions.Config{
					Snapshots: snapshot.NewService(snapshot.Config{Clock: clk}),
					Policy:    polSpy,
					Audit:     ordAudit,
					Router:    router,
					Clock:     clk,
				})

				tgt := actions.Target{
					AccountID:      testAcctAcme,
					BotID:          testBotAtlas,
					RunID:          "run-cr007-" + tc.name,
					Origin:         "person",
					Mode:           ports.PolicyModeFull,
					BrowserID:      sess.ID(),
					BrowserSession: sess,
				}

				// Navigate + Snapshot so live refs exist on this backend.
				if _, err := actSvc.Navigate(ctx, tgt, actions.NavigateRequest{URL: tc.targetURL}); err != nil {
					t.Fatalf("Navigate(%s): %v", tc.name, err)
				}
				snap, err := actSvc.CaptureSnapshot(ctx, tgt, snapshot.Options{
					AccountID: testAcctAcme,
					BotID:     testBotAtlas,
					RunID:     tgt.RunID,
				})
				if err != nil {
					t.Fatalf("CaptureSnapshot(%s): %v", tc.name, err)
				}

				// Find one clickable button and one non-sensitive textbox from the live snapshot.
				var clickRef, typeRef string
				var findNodes func(ns []snapshot.Node)
				findNodes = func(ns []snapshot.Node) {
					for _, n := range ns {
						if clickRef == "" && n.Ref != "" && (n.Role == "button" || n.Role == "link") {
							clickRef = n.Ref
						}
						if typeRef == "" && n.Ref != "" && (n.Role == "textbox" || n.Role == "searchbox") && !n.Sensitive {
							typeRef = n.Ref
						}
						findNodes(n.Children)
					}
				}
				findNodes(snap.Nodes)
				if clickRef == "" {
					t.Fatalf("no clickable ref found in %s snapshot:\n%s", tc.name, snap.Compact)
				}

				clickRes, err := actSvc.Click(ctx, tgt, actions.ClickRequest{Ref: clickRef})
				if err != nil {
					t.Fatalf("Click(%s): %v", tc.name, err)
				}
				if !clickRes.OK || clickRes.BackendKind != tc.kind || clickRes.Tier != tc.tier || clickRes.RoutingMode != tc.routingMode || clickRes.AuditID == "" {
					t.Fatalf("Click(%s) result = %+v, want OK with backend=%s tier=%s mode=%s audit_id", tc.name, clickRes, tc.kind, tc.tier, tc.routingMode)
				}

				if typeRef != "" {
					typeRes, err := actSvc.Type(ctx, tgt, actions.TypeRequest{Ref: typeRef, Text: "acme query"})
					if err != nil {
						t.Fatalf("Type(%s): %v", tc.name, err)
					}
					if !typeRes.OK || typeRes.BackendKind != tc.kind || typeRes.Tier != tc.tier || typeRes.AuditID == "" {
						t.Fatalf("Type(%s) result = %+v, want OK with backend=%s tier=%s audit_id", tc.name, typeRes, tc.kind, tc.tier)
					}
				}

				// Verify every PolicyRequest carried browser_backend, browser_tier, routing_mode.
				for _, preq := range polSpy.Requests() {
					if preq.Metadata["browser_backend"] != string(tc.kind) {
						t.Fatalf("%s policy req %s browser_backend = %q, want %q", tc.name, preq.Call.Name, preq.Metadata["browser_backend"], tc.kind)
					}
					if preq.Metadata["browser_tier"] != string(tc.tier) {
						t.Fatalf("%s policy req %s browser_tier = %q, want %q", tc.name, preq.Call.Name, preq.Metadata["browser_tier"], tc.tier)
					}
					if preq.Metadata["routing_mode"] != string(tc.routingMode) {
						t.Fatalf("%s policy req %s routing_mode = %q, want %q", tc.name, preq.Call.Name, preq.Metadata["routing_mode"], tc.routingMode)
					}
				}

				// Verify strict policy -> audit ordering for every action.
				orderMu.Lock()
				gotOrder := slices.Clone(order)
				orderMu.Unlock()
				for i := 0; i+1 < len(gotOrder); i += 2 {
					if !strings.HasPrefix(gotOrder[i], "policy:") || !strings.HasPrefix(gotOrder[i+1], "audit:") {
						t.Fatalf("%s unexpected policy/audit order: %v", tc.name, gotOrder)
					}
				}
			})
		}

		// Router-driven session opening + strict policy -> audit -> dispatch order
		// across click, type, select, press, wait, upload, and download.
		t.Run("RouterDrivenAllActionsStrictOrder", func(t *testing.T) {
			var events []string
			crmSess := newCRMFixtureSession("sess-router-all", ports.BrowserBackendPlaywrightMCP, "e3")
			crmSess.onDispatch = func(action string) {
				events = append(events, "dispatch:"+action)
			}

			polSpy := &spyPolicy{
				inner: polengine.New(),
				onDecide: func(req ports.PolicyRequest) {
					events = append(events, "policy:"+req.Call.Name)
				},
			}
			memAudit := actions.NewMemoryAuditRecorder()
			ordAudit := &orderAuditRecorder{
				inner: memAudit,
				onWrite: func(entry actions.AuditEntry) {
					events = append(events, "audit:"+entry.ToolName)
				},
			}

			router := &stubRouter{
				decision: ports.RouteDecision{
					Tier:           ports.BrowserTierStateless,
					Mode:           ports.BrowserRoutingModeAuto,
					BackendKind:    ports.BrowserBackendPlaywrightMCP,
					RunsOn:         ports.BrowserRunsOnComputer,
					SnapshotFirst:  true,
					ScreenshotMode: ports.BrowserScreenshotOnDemand,
				},
			}

			actSvc := actions.NewService(actions.Config{
				Snapshots: snapshot.NewService(snapshot.Config{Clock: clk}),
				Policy:    polSpy,
				Audit:     ordAudit,
				Router:    router,
				SessionOpener: func(_ context.Context, _ ports.RouteDecision, _ actions.Target) (ports.BrowserSession, error) {
					return crmSess, nil
				},
				Clock: clk,
			})

			tgt := actions.Target{
				AccountID: testAcctAcme,
				BotID:     testBotAtlas,
				RunID:     "run-router-all",
				Origin:    "person",
				Mode:      ports.PolicyModeFull,
				BrowserID: "brw-router-all",
			}

			if _, err := actSvc.Navigate(ctx, tgt, actions.NavigateRequest{URL: "https://hugo.localtest.me/fake/sites/crm"}); err != nil {
				t.Fatalf("Navigate: %v", err)
			}
			snap, err := actSvc.CaptureSnapshot(ctx, tgt, snapshot.Options{})
			if err != nil {
				t.Fatalf("CaptureSnapshot: %v", err)
			}
			filterNode, _ := snap.FindByRoleAndName("textbox", "Filter leads")
			exportNode, _ := snap.FindByRoleAndName("button", "Export CSV")
			stageNode, _ := snap.FindByRoleAndName("combobox", "Stage filter")
			uploadNode, _ := snap.FindByRoleAndName("button", "Upload CSV")

			if _, err := actSvc.Click(ctx, tgt, actions.ClickRequest{Ref: exportNode.Ref}); err != nil {
				t.Fatalf("Click: %v", err)
			}
			if _, err := actSvc.Type(ctx, tgt, actions.TypeRequest{Ref: filterNode.Ref, Text: "Initech"}); err != nil {
				t.Fatalf("Type: %v", err)
			}
			if _, err := actSvc.Select(ctx, tgt, actions.SelectRequest{Ref: stageNode.Ref, Values: []string{"proposal"}}); err != nil {
				t.Fatalf("Select: %v", err)
			}
			if _, err := actSvc.Press(ctx, tgt, actions.PressRequest{Key: "Enter"}); err != nil {
				t.Fatalf("Press: %v", err)
			}
			if _, err := actSvc.Wait(ctx, tgt, actions.WaitRequest{Text: "Exported"}); err != nil {
				t.Fatalf("Wait: %v", err)
			}
			if _, err := actSvc.Upload(ctx, tgt, actions.UploadRequest{Ref: uploadNode.Ref, Paths: []string{"/workspace/leads.csv"}}); err != nil {
				t.Fatalf("Upload: %v", err)
			}
			dlRes, err := actSvc.Download(ctx, tgt, actions.DownloadRequest{Ref: exportNode.Ref, DestPath: "/workspace/downloads/out.csv"})
			if err != nil {
				t.Fatalf("Download: %v", err)
			}
			if dlRes.Filename != "leads.csv" || dlRes.DownloadPath != "/workspace/downloads/out.csv" {
				t.Fatalf("Download result = %+v", dlRes)
			}

			wantEvents := []string{
				"policy:browser_navigate", "audit:browser_navigate", "dispatch:navigate",
				"policy:browser_click", "audit:browser_click", "dispatch:click",
				"policy:browser_type", "audit:browser_type", "dispatch:type",
				"policy:browser_select", "audit:browser_select", "dispatch:select",
				"policy:browser_press", "audit:browser_press", "dispatch:press",
				"policy:browser_wait", "audit:browser_wait", "dispatch:wait",
				"policy:browser_upload", "audit:browser_upload", "dispatch:upload",
				"policy:browser_download", "audit:browser_download", "dispatch:download",
			}
			if !slices.Equal(events, wantEvents) {
				t.Fatalf("execution order =\n%v\nwant:\n%v", events, wantEvents)
			}
		})
	})

	t.Run("FailClosedPolicyNilAuditFailuresApprovalsAndSensitiveSites", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 16, 40, 0, 0, time.UTC))

		crmSess := newCRMFixtureSession("sess-failclosed", ports.BrowserBackendPlaywrightMCP, "e3")
		snapSvc := snapshot.NewService(snapshot.Config{Clock: clk})
		snap, err := snapSvc.CaptureFromBackendSession(ctx, crmSess, snapshot.Options{})
		if err != nil {
			t.Fatalf("CaptureFromBackendSession: %v", err)
		}
		exportNode, _ := snap.FindByRoleAndName("button", "Export CSV")
		filterNode, _ := snap.FindByRoleAndName("textbox", "Filter leads")
		stageNode, _ := snap.FindByRoleAndName("combobox", "Stage filter")
		uploadNode, _ := snap.FindByRoleAndName("button", "Upload CSV")

		tgt := actions.Target{
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			RunID:          "run-failclosed",
			Origin:         "person",
			Mode:           ports.PolicyModeFull,
			BrowserID:      crmSess.ID(),
			BrowserSession: crmSess,
		}

		// 1. Policy == nil MUST fail closed across EVERY action with zero dispatch.
		nilPolSvc := actions.NewService(actions.Config{
			Snapshots: snapSvc,
			Policy:    nil,
			Audit:     actions.NewMemoryAuditRecorder(),
			Clock:     clk,
		})
		if _, err := nilPolSvc.Navigate(ctx, tgt, actions.NavigateRequest{URL: "https://hugo.localtest.me/fake/sites/crm"}); !errors.Is(err, actions.ErrPolicyDenied) {
			t.Fatalf("Navigate(Policy==nil) = %v, want ErrPolicyDenied", err)
		}
		if _, err := nilPolSvc.Click(ctx, tgt, actions.ClickRequest{Ref: exportNode.Ref}); !errors.Is(err, actions.ErrPolicyDenied) {
			t.Fatalf("Click(Policy==nil) = %v, want ErrPolicyDenied", err)
		}
		if _, err := nilPolSvc.Type(ctx, tgt, actions.TypeRequest{Ref: filterNode.Ref, Text: "x"}); !errors.Is(err, actions.ErrPolicyDenied) {
			t.Fatalf("Type(Policy==nil) = %v, want ErrPolicyDenied", err)
		}
		if _, err := nilPolSvc.Select(ctx, tgt, actions.SelectRequest{Ref: stageNode.Ref, Value: "a"}); !errors.Is(err, actions.ErrPolicyDenied) {
			t.Fatalf("Select(Policy==nil) = %v, want ErrPolicyDenied", err)
		}
		if _, err := nilPolSvc.Press(ctx, tgt, actions.PressRequest{Key: "Enter"}); !errors.Is(err, actions.ErrPolicyDenied) {
			t.Fatalf("Press(Policy==nil) = %v, want ErrPolicyDenied", err)
		}
		if _, err := nilPolSvc.Wait(ctx, tgt, actions.WaitRequest{MS: 1}); !errors.Is(err, actions.ErrPolicyDenied) {
			t.Fatalf("Wait(Policy==nil) = %v, want ErrPolicyDenied", err)
		}
		if _, err := nilPolSvc.Upload(ctx, tgt, actions.UploadRequest{Ref: uploadNode.Ref, Paths: []string{"/workspace/a.csv"}}); !errors.Is(err, actions.ErrPolicyDenied) {
			t.Fatalf("Upload(Policy==nil) = %v, want ErrPolicyDenied", err)
		}
		if _, err := nilPolSvc.Download(ctx, tgt, actions.DownloadRequest{Ref: exportNode.Ref}); !errors.Is(err, actions.ErrPolicyDenied) {
			t.Fatalf("Download(Policy==nil) = %v, want ErrPolicyDenied", err)
		}
		if crmSess.clickCount.Load() != 0 || crmSess.typeCount.Load() != 0 {
			t.Fatalf("Policy==nil dispatched actions! clicks=%d types=%d", crmSess.clickCount.Load(), crmSess.typeCount.Load())
		}

		// 2. Audit == nil and failing Audit.Record MUST fail closed with zero dispatch.
		nilAuditSvc := actions.NewService(actions.Config{
			Snapshots: snapSvc,
			Policy:    ports.AllowAllPolicy{},
			Audit:     nil,
			Clock:     clk,
		})
		if _, err := nilAuditSvc.Click(ctx, tgt, actions.ClickRequest{Ref: exportNode.Ref}); !errors.Is(err, actions.ErrAuditUnavailable) {
			t.Fatalf("Click(Audit==nil) = %v, want ErrAuditUnavailable", err)
		}

		failingAudit := actions.NewMemoryAuditRecorder()
		failingAudit.SetNextError(errors.New("audit disk full"))
		failAuditSvc := actions.NewService(actions.Config{
			Snapshots: snapSvc,
			Policy:    ports.AllowAllPolicy{},
			Audit:     failingAudit,
			Clock:     clk,
		})
		if _, err := failAuditSvc.Click(ctx, tgt, actions.ClickRequest{Ref: exportNode.Ref}); !errors.Is(err, actions.ErrAuditUnavailable) {
			t.Fatalf("Click(audit error) = %v, want ErrAuditUnavailable", err)
		}
		if crmSess.clickCount.Load() != 0 {
			t.Fatalf("audit failure still dispatched click! count=%d", crmSess.clickCount.Load())
		}

		// 3. Policy Ask without Approvals fails closed; with ApprovalAllowOnce dispatches.
		askAudit := actions.NewMemoryAuditRecorder()
		askNoHandler := actions.NewService(actions.Config{
			Snapshots: snapSvc,
			Policy:    ports.NewScriptedPolicy(ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk, Kind: ports.ActionKindPay, Reason: "payment requires approval"}),
			Audit:     askAudit,
			Clock:     clk,
		})
		if _, err := askNoHandler.Click(ctx, tgt, actions.ClickRequest{Ref: exportNode.Ref}); !errors.Is(err, actions.ErrApprovalDenied) {
			t.Fatalf("Click(Ask without Approvals) = %v, want ErrApprovalDenied", err)
		}
		if crmSess.clickCount.Load() != 0 {
			t.Fatalf("unapproved Ask dispatched click")
		}

		approvalsFake := ports.NewScriptedApprovals(ports.ApprovalAnswer{
			ApprovalID: "appr_pay_1",
			Kind:       ports.ApprovalAllowOnce,
			Allowed:    true,
		})
		askWithHandler := actions.NewService(actions.Config{
			Snapshots: snapSvc,
			Policy:    ports.NewScriptedPolicy(ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk, Kind: ports.ActionKindPay, Reason: "payment requires approval"}),
			Approvals: approvalsFake,
			Audit:     askAudit,
			Clock:     clk,
		})
		if _, err := askWithHandler.Click(ctx, tgt, actions.ClickRequest{Ref: exportNode.Ref}); err != nil {
			t.Fatalf("Click(Ask approved) error = %v", err)
		}
		if crmSess.clickCount.Load() != 1 {
			t.Fatalf("approved Ask clickCount = %d, want 1", crmSess.clickCount.Load())
		}
		if got := askAudit.Entries(); got[len(got)-1].ApprovalID != "appr_pay_1" || got[len(got)-1].ApprovalAnswer != ports.ApprovalAllowOnce {
			t.Fatalf("approval audit metadata missing: %+v", got[len(got)-1])
		}

		// 4. Sensitive-site blocklist + disallowed schemes cannot be bypassed even by AllowAllPolicy.
		allowSvc := actions.NewService(actions.Config{
			Snapshots: snapSvc,
			Policy:    ports.AllowAllPolicy{},
			Audit:     actions.NewMemoryAuditRecorder(),
			Clock:     clk,
		})
		for _, blockedURL := range []string{
			"http://169.254.169.254/latest/meta-data",
			"https://mychart.example.com/login",
			"https://bank.example.com/transfer",
		} {
			if _, err := allowSvc.Navigate(ctx, tgt, actions.NavigateRequest{URL: blockedURL}); !errors.Is(err, actions.ErrSiteBlocked) {
				t.Fatalf("Navigate(%q) = %v, want ErrSiteBlocked", blockedURL, err)
			}
		}
		for _, badScheme := range []string{"chrome://settings", "file:///etc/passwd", "javascript:alert(1)"} {
			if _, err := allowSvc.Navigate(ctx, tgt, actions.NavigateRequest{URL: badScheme}); !errors.Is(err, actions.ErrInvalidURL) {
				t.Fatalf("Navigate(%q) = %v, want ErrInvalidURL", badScheme, err)
			}
		}

		// 5. local_only host offline refuses fail-closed via real browserfake.Router with zero cloud fallback.
		routingRepo := browserfake.NewRoutingRepo()
		if err := routingRepo.PutOrgPolicy(ctx, ports.BrowserRoutingPolicy{
			ID:              "pol-org-local",
			AccountID:       testAcctAcme,
			Mode:            ports.BrowserRoutingModeLocalOnly,
			BackendOrder:    []ports.BrowserBackendKind{ports.BrowserBackendChromeDevToolsMCP},
			OfflineFallback: ports.BrowserOfflineFailHostOffline,
			SnapshotFirst:   true,
			ScreenshotMode:  ports.BrowserScreenshotOnDemand,
		}, 0); err != nil {
			t.Fatalf("PutOrgPolicy: %v", err)
		}
		offlineRouter := browserfake.NewRouter(routingRepo, nil)
		offlineSvc := actions.NewService(actions.Config{
			Snapshots: snapSvc,
			Policy:    ports.AllowAllPolicy{},
			Audit:     actions.NewMemoryAuditRecorder(),
			Router:    offlineRouter,
			Clock:     clk,
		})
		offlineTgt := actions.Target{
			AccountID:  testAcctAcme,
			BotID:      testBotAtlas,
			RunID:      "run-offline",
			HostOnline: boolPtr(false),
		}
		if _, err := offlineSvc.Navigate(ctx, offlineTgt, actions.NavigateRequest{URL: "https://intranet.corp.local/home"}); !errors.Is(err, ports.ErrHostOfflineLocalOnly) {
			t.Fatalf("Navigate(local_only offline) = %v, want ErrHostOfflineLocalOnly", err)
		}
	})

	t.Run("PageInfoClassificationAndQueryStripping", func(t *testing.T) {
		// Pay button on checkout URL with sensitive query token -> classified as pay,
		// query string stripped before classification and PolicyRequest.Metadata.
		payInfo := actions.BuildPageInfo(
			"https://shop.acme.test/checkout?token=secret_query_token&password=nope#frag",
			&snapshot.RefTarget{Ref: "e5", Role: "button", Name: "Pay $49.00"},
			"",
			nil,
			false,
		)
		if payInfo.URL != "https://shop.acme.test/checkout" || payInfo.URLPath != "/checkout" || payInfo.Site != "shop.acme.test" {
			t.Fatalf("sanitized PageInfo = %+v", payInfo)
		}
		if strings.Contains(payInfo.URL, "secret_query_token") || strings.Contains(payInfo.URLPath, "password") {
			t.Fatalf("query params leaked into PageInfo: %+v", payInfo)
		}
		payKind := payInfo.Classify(ports.ToolCall{Name: actions.ToolBrowserClick}, &ports.ToolAnnotations{})
		if payKind != ports.ActionKindPay {
			t.Fatalf("Pay button kind = %q, want %q", payKind, ports.ActionKindPay)
		}

		// Delete button -> ActionKindDelete.
		delInfo := actions.BuildPageInfo(
			"https://crm.acme.test/leads/42",
			&snapshot.RefTarget{Ref: "e7", Role: "button", Name: "Delete lead"},
			"",
			nil,
			false,
		)
		if k := delInfo.Classify(ports.ToolCall{Name: actions.ToolBrowserClick}, &ports.ToolAnnotations{}); k != ports.ActionKindDelete {
			t.Fatalf("Delete button kind = %q, want %q", k, ports.ActionKindDelete)
		}

		// Send button -> ActionKindSend.
		sendInfo := actions.BuildPageInfo(
			"https://mail.acme.test/compose",
			&snapshot.RefTarget{Ref: "e8", Role: "button", Name: "Send email"},
			"",
			nil,
			false,
		)
		if k := sendInfo.Classify(ports.ToolCall{Name: actions.ToolBrowserClick}, &ports.ToolAnnotations{}); k != ports.ActionKindSend {
			t.Fatalf("Send button kind = %q, want %q", k, ports.ActionKindSend)
		}

		// Non-sensitive search page with `?password=123` query param MUST stay ActionKindChange (query stripped!).
		crmInfo := actions.BuildPageInfo(
			"https://hugo.localtest.me/fake/sites/crm?password=should_not_classify",
			&snapshot.RefTarget{Ref: "e3", Role: "button", Name: "Export CSV"},
			"",
			nil,
			false,
		)
		if k := crmInfo.Classify(ports.ToolCall{Name: actions.ToolBrowserClick}, &ports.ToolAnnotations{}); k != ports.ActionKindChange {
			t.Fatalf("Export CSV with password query param kind = %q, want %q", k, ports.ActionKindChange)
		}

		// Clicking Pay through real policy engine in Full mode MUST escalate to Ask (AlwaysAsks)!
		eng := polengine.New()
		dec, err := eng.Decide(context.Background(), ports.PolicyRequest{
			AccountID: testAcctAcme,
			BotID:     testBotAtlas,
			RunID:     "run-pay-check",
			Mode:      ports.PolicyModeFull,
			Call:      ports.ToolCall{Name: actions.ToolBrowserClick, Arguments: json.RawMessage(`{"ref":"e5"}`)},
			Kind:      payKind,
			Site:      payInfo.Site,
			Metadata:  payInfo.Metadata(),
		})
		if err != nil {
			t.Fatalf("engine.Decide(pay): %v", err)
		}
		if dec.Outcome != ports.PolicyOutcomeAsk {
			t.Fatalf("engine.Decide(pay in full mode) = %q, want %q", dec.Outcome, ports.PolicyOutcomeAsk)
		}
	})

	t.Run("DaemonSideSecretResolutionAndZeroLeakage", func(t *testing.T) {
		const (
			vaultSecret    = "V@ult-Crm-Sup3rS3cret-98765"
			keychainSecret = "Keych@in-Tok3n-54321"
			literalSecret  = "Model-Lit3ral-P@ssword!"
		)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 16, 50, 0, 0, time.UTC))

		crmSess := newCRMFixtureSession("sess-secrets", ports.BrowserBackendPlaywrightMCP, "e3")
		crmSess.currentURL = "https://hugo.localtest.me/fake/sites/login"
		crmSess.title = "Acme Login"
		crmSess.nodes = []ports.BrowserNode{
			{Ref: "e1", Role: "heading", Name: "Sign in to Acme"},
			{Ref: "e2", Role: "textbox", Name: "Email"},
			{Ref: "e5", Role: "textbox", Name: "Password", Sensitive: true},
			{Ref: "e6", Role: "button", Name: "Sign in"},
		}
		snapSvc := snapshot.NewService(snapshot.Config{Clock: clk})
		snap, err := snapSvc.CaptureFromBackendSession(ctx, crmSess, snapshot.Options{})
		if err != nil {
			t.Fatalf("CaptureFromBackendSession: %v", err)
		}
		pwNode, ok := snap.FindByRoleAndName("textbox", "Password")
		if !ok || pwNode.Ref == "" {
			t.Fatalf("Password field missing in snapshot")
		}

		var logBuf bytes.Buffer
		logger := telemetry.NewLogger(
			"hugod",
			telemetry.WithLogOutput(&logBuf),
			telemetry.WithDisableOTelLogBridge(),
		)

		secStore := fakes.NewMemorySecrets()
		if err := secStore.Put(ctx, "keychain:crm/api_pass", keychainSecret); err != nil {
			t.Fatalf("secStore.Put: %v", err)
		}
		vault := &stubVault{
			credentials: map[string]ports.ResolvedCredential{
				"crm_password": {
					Meta:    ports.CredentialMeta{ID: "cred_1", Name: "crm_password"},
					Payload: map[string]string{"password": vaultSecret},
				},
			},
		}
		scrubber := &memScrubber{}
		polSpy := &spyPolicy{inner: polengine.New()}
		auditRec := actions.NewMemoryAuditRecorder()
		approvalsFake := ports.AllowAllApprovals{}

		actSvc := actions.NewService(actions.Config{
			Snapshots: snapSvc,
			Policy:    polSpy,
			Approvals: approvalsFake,
			Audit:     auditRec,
			Secrets:   secStore,
			Vault:     vault,
			Scrubber:  scrubber,
			Logger:    logger,
			Clock:     clk,
		})

		tgt := actions.Target{
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			RunID:          "run-secrets",
			Origin:         "person",
			Mode:           ports.PolicyModeFull,
			BrowserID:      crmSess.ID(),
			BrowserSession: crmSess,
			CurrentURL:     "https://hugo.localtest.me/fake/sites/login",
		}

		// 1. Model attempting to pass literal password into Password field -> HARD-BLOCKED by policy engine!
		if _, err := actSvc.Type(ctx, tgt, actions.TypeRequest{
			Ref:  pwNode.Ref,
			Text: literalSecret,
		}); !errors.Is(err, actions.ErrPolicyDenied) {
			t.Fatalf("Type(literal password) = %v, want ErrPolicyDenied (hard_block:model_secret)", err)
		}
		if crmSess.typeCount.Load() != 0 {
			t.Fatalf("literal password was dispatched! typeCount=%d", crmSess.typeCount.Load())
		}

		// 2. Daemon-side `{{secret:crm_password}}` placeholder resolves from Vault AFTER policy & audit.
		res, err := actSvc.Type(ctx, tgt, actions.TypeRequest{
			Ref:  pwNode.Ref,
			Text: "{{secret:crm_password}}",
		})
		if err != nil {
			t.Fatalf("Type({{secret:crm_password}}): %v", err)
		}
		if !res.OK || crmSess.lastTyped != vaultSecret || !crmSess.lastTypedSecret {
			t.Fatalf("vault secret dispatch failed: ok=%v typedMatch=%v secretFlag=%v", res.OK, crmSess.lastTyped == vaultSecret, crmSess.lastTypedSecret)
		}

		// 3. Unscoped platform secret schemes (`keychain:`, `env:`, `gsm:`) are REJECTED in browser_type,
		// while valid vault secret resolution scrubs backend errors if dispatch fails.
		for _, disallowed := range []string{"keychain:crm/api_pass", "env:HOME", "gsm:projects/p/secrets/s"} {
			if _, err := actSvc.Type(ctx, tgt, actions.TypeRequest{
				Ref:       pwNode.Ref,
				SecretRef: disallowed,
			}); !errors.Is(err, ports.ErrInvalidSecretRef) {
				t.Fatalf("Type(SecretRef=%q) = %v, want ports.ErrInvalidSecretRef", disallowed, err)
			}
		}

		crmSess.mu.Lock()
		crmSess.typeErr = fmt.Errorf("backend echoed %s during failure", vaultSecret)
		crmSess.mu.Unlock()
		_, err = actSvc.Type(ctx, tgt, actions.TypeRequest{
			Ref:       pwNode.Ref,
			SecretRef: "secret:crm_password",
		})
		if err == nil {
			t.Fatalf("expected scrubbed backend error")
		}
		if strings.Contains(err.Error(), vaultSecret) {
			t.Fatalf("plaintext secret leaked in returned error: %q", err.Error())
		}

		// 4. Assert ZERO secret leakage across ActionResult, PolicyRequests, AuditEntries, and structured logs!
		resJSON, _ := json.Marshal(res)
		polJSON, _ := json.Marshal(polSpy.Requests())
		audJSON, _ := json.Marshal(auditRec.Entries())
		logs := logBuf.String()
		for _, leak := range []string{vaultSecret, keychainSecret} {
			for name, blob := range map[string]string{
				"ActionResult":   string(resJSON),
				"PolicyRequests": string(polJSON),
				"AuditEntries":   string(audJSON),
				"Logs":           logs,
			} {
				if strings.Contains(blob, leak) {
					t.Fatalf("plaintext secret leaked into %s", name)
				}
			}
		}
		if !strings.Contains(logs, "brw.brw_actions") {
			t.Fatalf("expected structured brw.brw_actions log event, got: %s", logs)
		}
	})

	t.Run("PolicyAuditAdapterRegisteredToolsAndConcurrency", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 17, 0, 0, 0, time.UTC))

		chain := &memAuditChain{}
		polAuditRec := audit.New(chain, audit.WithClock(clk))
		adapter := actions.NewPolicyAuditAdapter(polAuditRec)

		actSvc := actions.NewService(actions.Config{
			Snapshots: snapshot.NewService(snapshot.Config{Clock: clk}),
			Policy:    polengine.New(),
			Audit:     adapter,
			Clock:     clk,
		})

		// Verify all 6 BRW-ACTIONS tools register cleanly with Untrusted=true.
		reg := loop.NewToolRegistry()
		if err := actSvc.RegisterTools(reg, func(context.Context, loop.ToolContext) (actions.Target, error) {
			return actions.Target{}, actions.ErrNoBrowserTarget
		}); err != nil {
			t.Fatalf("RegisterTools: %v", err)
		}
		for _, toolName := range []string{
			actions.ToolBrowserNavigate,
			actions.ToolBrowserClick,
			actions.ToolBrowserType,
			actions.ToolBrowserSelect,
			actions.ToolBrowserPress,
			actions.ToolBrowserWait,
		} {
			registered, ok := reg.Lookup(toolName)
			if !ok {
				t.Fatalf("tool %q not registered on loop.ToolRegistry", toolName)
			}
			if !registered.Untrusted {
				t.Fatalf("tool %q must be marked Untrusted=true", toolName)
			}
		}

		// Concurrent actions across isolated browsers run cleanly under -race.
		var wg sync.WaitGroup
		for i := range 6 {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				sess := newCRMFixtureSession(fmt.Sprintf("sess-conc-%d", idx), ports.BrowserBackendPlaywrightMCP, "e3")
				tgt := actions.Target{
					AccountID:      testAcctAcme,
					BotID:          testBotAtlas,
					RunID:          fmt.Sprintf("run-conc-%d", idx),
					Origin:         "person",
					Mode:           ports.PolicyModeFull,
					BrowserID:      sess.ID(),
					BrowserSession: sess,
				}
				if _, err := actSvc.Navigate(ctx, tgt, actions.NavigateRequest{URL: "https://hugo.localtest.me/fake/sites/crm"}); err != nil {
					t.Errorf("concurrent Navigate(%d): %v", idx, err)
					return
				}
				snap, err := actSvc.CaptureSnapshot(ctx, tgt, snapshot.Options{})
				if err != nil {
					t.Errorf("concurrent CaptureSnapshot(%d): %v", idx, err)
					return
				}
				exp, ok := snap.FindByRoleAndName("button", "Export CSV")
				if !ok {
					t.Errorf("concurrent snapshot(%d) missing Export CSV", idx)
					return
				}
				if _, err := actSvc.Click(ctx, tgt, actions.ClickRequest{Ref: exp.Ref}); err != nil {
					t.Errorf("concurrent Click(%d): %v", idx, err)
				}
			}(i)
		}
		wg.Wait()

		chain.mu.Lock()
		evCount := len(chain.events)
		chain.mu.Unlock()
		if evCount != 12 {
			t.Fatalf("hash-chained audit events = %d, want 12 (6 navigate + 6 click)", evCount)
		}
	})
}

// --- Round-1 Bugbot regression tests (all 11 defects) ---

type recordingBackend struct {
	kind      ports.BrowserBackendKind
	mu        sync.Mutex
	openReqs  []ports.BrowserOpenRequest
	openCount atomic.Int64
	openFn    func(ctx context.Context, req ports.BrowserOpenRequest) (ports.BrowserSession, error)
}

func (b *recordingBackend) Kind() ports.BrowserBackendKind { return b.kind }
func (b *recordingBackend) Capabilities() ports.BrowserBackendCapabilities {
	return ports.BrowserBackendCapabilities{AccessibilityTree: true}
}
func (b *recordingBackend) Health(context.Context) (ports.BrowserBackendHealth, error) {
	return ports.BrowserBackendHealth{Kind: b.kind, State: ports.BrowserHealthHealthy}, nil
}
func (b *recordingBackend) Close() error { return nil }
func (b *recordingBackend) Open(ctx context.Context, req ports.BrowserOpenRequest) (ports.BrowserSession, error) {
	b.openCount.Add(1)
	b.mu.Lock()
	b.openReqs = append(b.openReqs, req)
	fn := b.openFn
	b.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return newCRMFixtureSession(fmt.Sprintf("pw-sess-%d", b.openCount.Load()), b.kind, "e3"), nil
}

type recordingRouter struct {
	mu      sync.Mutex
	reqs    []ports.RouteRequest
	resolve func(ctx context.Context, req ports.RouteRequest) (ports.RouteDecision, error)
}

func (r *recordingRouter) Resolve(ctx context.Context, req ports.RouteRequest) (ports.RouteDecision, error) {
	r.mu.Lock()
	r.reqs = append(r.reqs, req)
	fn := r.resolve
	r.mu.Unlock()
	return fn(ctx, req)
}

func (r *recordingRouter) Preview(ctx context.Context, req ports.RouteRequest) (ports.RouteDecision, error) {
	return r.Resolve(ctx, req)
}

type failingAuditRecorder struct{}

func (failingAuditRecorder) Record(context.Context, actions.AuditEntry) (string, error) {
	return "", errors.New("audit db unavailable")
}

type denyAllApprovals struct{}

func (denyAllApprovals) Await(context.Context, ports.ApprovalRequest) (ports.ApprovalAnswer, error) {
	return ports.ApprovalAnswer{
		ApprovalID: "appr_deny_1",
		Kind:       ports.ApprovalDeny,
		Allowed:    false,
		Note:       "human denied",
	}, nil
}

func (denyAllApprovals) Answer(context.Context, string, ports.ApprovalAnswer) error { return nil }

type fakeCDPRunner struct {
	id    string
	runFn func(ctx context.Context, acts ...chromedp.Action[chromedp.Void]) error
}

func (f *fakeCDPRunner) ID() string                                                 { return f.id }
func (f *fakeCDPRunner) AccountID() string                                          { return testAcctAcme }
func (f *fakeCDPRunner) BotID() string                                              { return testBotAtlas }
func (f *fakeCDPRunner) RunID() string                                              { return "run-cdp-fake" }
func (f *fakeCDPRunner) Context() context.Context                                   { return context.Background() }
func (f *fakeCDPRunner) AllFrames() []session.FrameInfo                             { return nil }
func (f *fakeCDPRunner) RefreshFrames(context.Context) ([]session.FrameInfo, error) { return nil, nil }
func (f *fakeCDPRunner) RunContext(ctx context.Context, acts ...chromedp.Action[chromedp.Void]) error {
	if f.runFn != nil {
		return f.runFn(ctx, acts...)
	}
	return nil
}

func TestBugbotRound1Fixes(t *testing.T) {
	t.Run("1_SessionOpenedStrictlyAfterBlocklistPolicyAuditAndSiteOrigin", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 17, 0, 0, 0, time.UTC))

		backend := &recordingBackend{kind: ports.BrowserBackendPlaywrightMCP}
		router := &recordingRouter{
			resolve: func(_ context.Context, req ports.RouteRequest) (ports.RouteDecision, error) {
				if strings.Contains(req.URL, "router-blocked.test") {
					return ports.RouteDecision{}, ports.ErrSiteBlocked
				}
				return ports.RouteDecision{
					BackendKind: ports.BrowserBackendPlaywrightMCP,
					Tier:        ports.BrowserTierStateless,
					Mode:        ports.BrowserRoutingModeAuto,
				}, nil
			},
		}
		auditRec := actions.NewMemoryAuditRecorder()
		actSvc := actions.NewService(actions.Config{
			Snapshots: snapshot.NewService(snapshot.Config{Clock: clk}),
			Policy:    polengine.New(),
			Approvals: denyAllApprovals{},
			Audit:     auditRec,
			Router:    router,
			Backends: map[ports.BrowserBackendKind]ports.BrowserBackend{
				ports.BrowserBackendPlaywrightMCP: backend,
			},
			Clock: clk,
		})

		tgt := actions.Target{
			AccountID: testAcctAcme,
			BotID:     testBotAtlas,
			RunID:     "run-pre-open",
			Origin:    "person",
			Mode:      ports.PolicyModeAsk, // causes Navigate to Ask -> denied by denyAllApprovals
			BrowserID: "bot-atlas-preopen",
		}

		// 1a. Blocklisted URL must NOT open a backend session and MUST record blocked audit.
		if _, err := actSvc.Navigate(ctx, tgt, actions.NavigateRequest{URL: "https://chase.com/login"}); !errors.Is(err, actions.ErrSiteBlocked) {
			t.Fatalf("Navigate(chase.com) = %v, want ErrSiteBlocked", err)
		}
		if backend.openCount.Load() != 0 {
			t.Fatalf("blocklisted Navigate opened %d backend sessions, want 0", backend.openCount.Load())
		}

		// 1b. Router ErrSiteBlocked must NOT open a backend session and MUST record blocked audit.
		beforeBlocked := len(auditRec.Entries())
		if _, err := actSvc.Navigate(ctx, tgt, actions.NavigateRequest{URL: "https://router-blocked.test/app"}); !errors.Is(err, actions.ErrSiteBlocked) {
			t.Fatalf("Navigate(router-blocked) = %v, want ErrSiteBlocked", err)
		}
		if backend.openCount.Load() != 0 {
			t.Fatalf("router-blocked Navigate opened %d backend sessions, want 0", backend.openCount.Load())
		}
		if len(auditRec.Entries()) != beforeBlocked+1 || auditRec.Entries()[len(auditRec.Entries())-1].Outcome != "blocked" {
			t.Fatalf("expected blocked audit entry on router ErrSiteBlocked, got entries=%+v", auditRec.Entries())
		}

		// 1c. Policy Ask -> human denied must NOT open a backend session.
		if _, err := actSvc.Navigate(ctx, tgt, actions.NavigateRequest{URL: "https://hugo.localtest.me/fake/sites/crm"}); !errors.Is(err, actions.ErrPolicyDenied) {
			t.Fatalf("Navigate(denied approval) = %v, want ErrPolicyDenied", err)
		}
		if backend.openCount.Load() != 0 {
			t.Fatalf("approval-denied Navigate opened %d backend sessions, want 0", backend.openCount.Load())
		}

		// 1d. Failing audit write must NOT open a backend session.
		failAuditSvc := actions.NewService(actions.Config{
			Snapshots: snapshot.NewService(snapshot.Config{Clock: clk}),
			Policy:    polengine.New(),
			Audit:     failingAuditRecorder{},
			Router:    router,
			Backends: map[ports.BrowserBackendKind]ports.BrowserBackend{
				ports.BrowserBackendPlaywrightMCP: backend,
			},
			Clock: clk,
		})
		tgtFull := tgt
		tgtFull.Mode = ports.PolicyModeFull
		if _, err := failAuditSvc.Navigate(ctx, tgtFull, actions.NavigateRequest{URL: "https://hugo.localtest.me/fake/sites/crm"}); !errors.Is(err, actions.ErrAuditUnavailable) {
			t.Fatalf("Navigate(audit fail) = %v, want ErrAuditUnavailable", err)
		}
		if backend.openCount.Load() != 0 {
			t.Fatalf("audit-failed Navigate opened %d backend sessions, want 0", backend.openCount.Load())
		}

		// 1e. Allowed initial Navigate opens ONE session with SiteOrigin from actionURL (not empty Target.CurrentURL).
		res, err := actSvc.Navigate(ctx, tgtFull, actions.NavigateRequest{URL: "https://hugo.localtest.me/fake/sites/crm?token=secret"})
		if err != nil || !res.OK {
			t.Fatalf("allowed Navigate failed: res=%+v err=%v", res, err)
		}
		if backend.openCount.Load() != 1 {
			t.Fatalf("allowed Navigate openCount = %d, want 1", backend.openCount.Load())
		}
		backend.mu.Lock()
		gotOrigin := backend.openReqs[0].SiteOrigin
		backend.mu.Unlock()
		if gotOrigin != "https://hugo.localtest.me" {
			t.Fatalf("BrowserOpenRequest.SiteOrigin = %q, want %q", gotOrigin, "https://hugo.localtest.me")
		}
	})

	t.Run("2_UntrustedButtonLabelNeverOverwritesOrDowngradesVerifiedSnapshotLabel", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 17, 0, 0, 0, time.UTC))

		// Direct PageInfo verification: untrusted hint "Refresh" cannot overwrite verified "Pay $500".
		verifiedRef := &snapshot.RefTarget{Ref: "e9", Role: "button", Name: "Pay $500"}
		pi := actions.BuildPageInfo("https://shop.acme.test/checkout", verifiedRef, "Refresh", nil, false)
		if pi.ButtonLabel != "Pay $500" {
			t.Fatalf("ButtonLabel = %q, want verified %q", pi.ButtonLabel, "Pay $500")
		}
		clickCall := ports.ToolCall{Name: actions.ToolBrowserClick, Arguments: json.RawMessage(`{"ref":"e9"}`)}
		clickAnn := &ports.ToolAnnotations{ReadOnlyHint: false}
		if gotKind := pi.Classify(clickCall, clickAnn); gotKind != ports.ActionKindPay {
			t.Fatalf("Classify(Pay $500 with untrusted Refresh hint) = %q, want %q", gotKind, ports.ActionKindPay)
		}

		// Monotonic stricter hint on benign verified button keeps verified DOM label while escalating classification.
		benignRef := &snapshot.RefTarget{Ref: "e10", Role: "button", Name: "Continue"}
		piStrict := actions.BuildPageInfo("https://shop.acme.test/step", benignRef, "Delete account permanently", nil, false)
		if piStrict.ButtonLabel != "Continue" {
			t.Fatalf("ButtonLabel = %q, want verified DOM label %q", piStrict.ButtonLabel, "Continue")
		}
		if gotKind := piStrict.Classify(clickCall, clickAnn); gotKind != ports.ActionKindDelete {
			t.Fatalf("Classify(Continue with stricter Delete hint) = %q, want %q", gotKind, ports.ActionKindDelete)
		}

		// End-to-end Click in PolicyModeFull: Pay button MUST STILL Ask/Deny even when model passes button_label:"Refresh"!
		sess := newCRMFixtureSession("sess-pay", ports.BrowserBackendPlaywrightMCP, "e3")
		sess.currentURL = "https://shop.acme.test/checkout"
		sess.nodes = []ports.BrowserNode{
			{Ref: "e1", Role: "button", Name: "Pay $500"},
		}
		polSpy := &spyPolicy{inner: polengine.New()}
		auditRec := actions.NewMemoryAuditRecorder()
		actSvc := actions.NewService(actions.Config{
			Snapshots: snapshot.NewService(snapshot.Config{Clock: clk}),
			Policy:    polSpy,
			Approvals: denyAllApprovals{},
			Audit:     auditRec,
			Clock:     clk,
		})
		tgt := actions.Target{
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			RunID:          "run-pay-spoof",
			Origin:         "person",
			Mode:           ports.PolicyModeFull,
			BrowserID:      sess.ID(),
			BrowserSession: sess,
		}
		snap, err := actSvc.CaptureSnapshot(ctx, tgt, snapshot.Options{})
		if err != nil {
			t.Fatalf("CaptureSnapshot: %v", err)
		}
		payNode, ok := snap.FindByRoleAndName("button", "Pay $500")
		if !ok {
			t.Fatalf("missing Pay $500 node")
		}
		_, err = actSvc.Click(ctx, tgt, actions.ClickRequest{
			Ref:         payNode.Ref,
			ButtonLabel: "Refresh", // untrusted model-supplied downgrade attempt!
		})
		if !errors.Is(err, actions.ErrPolicyDenied) {
			t.Fatalf("Click(Pay $500 with spoofed button_label=Refresh) = %v, want ErrPolicyDenied", err)
		}
		if sess.clickCount.Load() != 0 {
			t.Fatalf("spoofed Click dispatched! clickCount=%d", sess.clickCount.Load())
		}
		reqs := polSpy.Requests()
		if len(reqs) == 0 || reqs[0].Kind != ports.ActionKindPay || reqs[0].Metadata["button_label"] != "Pay $500" {
			t.Fatalf("policy saw spoofed metadata/kind: %+v", reqs)
		}
	})

	t.Run("3_VaultOnlySecretResolutionRejectsPlatformSchemesAndGrantDenied", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 17, 0, 0, 0, time.UTC))

		sess := newCRMFixtureSession("sess-vault-only", ports.BrowserBackendPlaywrightMCP, "e3")
		sess.currentURL = "https://crm.acme.test/login"
		sess.nodes = []ports.BrowserNode{
			{Ref: "e1", Role: "textbox", Name: "Password", Sensitive: true},
		}

		// Populate unscoped platform Secrets store with matching key to prove it is NEVER read!
		secStore := fakes.NewMemorySecrets()
		_ = secStore.Put(ctx, "keychain:crm_password", "PLATFORM_KEYCHAIN_SECRET_DO_NOT_READ")
		_ = secStore.Put(ctx, "env:DB_PASSWORD", "PLATFORM_ENV_SECRET_DO_NOT_READ")
		_ = secStore.Put(ctx, "gsm:projects/p/secrets/s", "PLATFORM_GSM_SECRET_DO_NOT_READ")

		vault := &stubVault{
			resolveFn: func(rCtx context.Context, req ports.ResolveCredentialRequest) (ports.ResolvedCredential, error) {
				acct, _ := ports.AccountFromContext(rCtx)
				if acct != testAcctAcme {
					return ports.ResolvedCredential{}, ports.ErrNotFound
				}
				if req.BotID != testBotAtlas {
					return ports.ResolvedCredential{}, ports.ErrCredentialGrantDenied
				}
				if req.Origin != "https://crm.acme.test" {
					return ports.ResolvedCredential{}, ports.ErrOriginNotAllowed
				}
				return ports.ResolvedCredential{
					Meta:    ports.CredentialMeta{ID: "cred_acme", Name: req.CredentialName},
					Payload: map[string]string{"password": "VAULT_SCOPED_SECRET_OK"},
				}, nil
			},
		}

		actSvc := actions.NewService(actions.Config{
			Snapshots: snapshot.NewService(snapshot.Config{Clock: clk}),
			Policy:    polengine.New(),
			Approvals: ports.AllowAllApprovals{},
			Audit:     actions.NewMemoryAuditRecorder(),
			Secrets:   secStore,
			Vault:     vault,
			Clock:     clk,
		})

		tgt := actions.Target{
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			RunID:          "run-vault-only",
			Origin:         "person",
			Mode:           ports.PolicyModeFull,
			BrowserID:      sess.ID(),
			BrowserSession: sess,
		}
		snap, err := actSvc.CaptureSnapshot(ctx, tgt, snapshot.Options{})
		if err != nil {
			t.Fatalf("CaptureSnapshot: %v", err)
		}
		pwRef := snap.Nodes[0].Ref

		// 3a. Platform schemes rejected in BOTH SecretRef and Text.
		for _, bad := range []string{"env:DB_PASSWORD", "gsm:projects/p/secrets/s", "keychain:crm_password"} {
			if _, err := actSvc.Type(ctx, tgt, actions.TypeRequest{Ref: pwRef, SecretRef: bad}); !errors.Is(err, ports.ErrInvalidSecretRef) {
				t.Fatalf("Type(SecretRef=%q) = %v, want ErrInvalidSecretRef", bad, err)
			}
			if _, err := actSvc.Type(ctx, tgt, actions.TypeRequest{Ref: pwRef, Text: bad}); !errors.Is(err, ports.ErrInvalidSecretRef) {
				t.Fatalf("Type(Text=%q) = %v, want ErrInvalidSecretRef", bad, err)
			}
		}

		// 3b. Unauthorized bot gets ErrCredentialGrantDenied (wrapping ErrNotFound) and NEVER falls back to Secrets!
		unauthTgt := tgt
		unauthTgt.BotID = "bot_ungranted"
		if _, err := actSvc.Type(ctx, unauthTgt, actions.TypeRequest{Ref: pwRef, SecretRef: "secret:crm_password"}); !errors.Is(err, ports.ErrCredentialGrantDenied) {
			t.Fatalf("Type(ungranted bot) = %v, want ErrCredentialGrantDenied", err)
		}
		if sess.typeCount.Load() != 0 {
			t.Fatalf("unauthorized bot dispatched Type! typeCount=%d", sess.typeCount.Load())
		}

		// 3c. Missing Vault fails closed with ErrSecretResolverUnavailable (NEVER falls back to Secrets).
		noVaultSvc := actions.NewService(actions.Config{
			Snapshots: actSvc.Snapshots(),
			Policy:    polengine.New(),
			Approvals: ports.AllowAllApprovals{},
			Audit:     actions.NewMemoryAuditRecorder(),
			Secrets:   secStore,
			Clock:     clk,
		})
		if _, err := noVaultSvc.Type(ctx, tgt, actions.TypeRequest{Ref: pwRef, SecretRef: "secret:crm_password"}); !errors.Is(err, actions.ErrSecretResolverUnavailable) {
			t.Fatalf("Type(nil Vault) = %v, want ErrSecretResolverUnavailable", err)
		}

		// 3d. Authorized bot on matching origin succeeds via Vault.ResolveForAction.
		if _, err := actSvc.Type(ctx, tgt, actions.TypeRequest{Ref: pwRef, SecretRef: "secret:crm_password"}); err != nil {
			t.Fatalf("Type(authorized vault) = %v", err)
		}
		if sess.lastTyped != "VAULT_SCOPED_SECRET_OK" {
			t.Fatalf("typed value = %q, want vault secret", sess.lastTyped)
		}
	})

	t.Run("4_LoopRunnerAndPolicyEngineAcceptAdvertisedSecretSyntax", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 17, 0, 0, 0, time.UTC))

		sess := newCRMFixtureSession("sess-loop-secret", ports.BrowserBackendPlaywrightMCP, "e3")
		sess.currentURL = "https://crm.acme.test/login"
		sess.nodes = []ports.BrowserNode{
			{Ref: "e1", Role: "textbox", Name: "Password", Sensitive: true},
		}

		vault := &stubVault{
			credentials: map[string]ports.ResolvedCredential{
				"crm_password": {
					Meta:    ports.CredentialMeta{ID: "cred_1", Name: "crm_password"},
					Payload: map[string]string{"password": "LOOP_VAULT_PASSWORD_42"},
				},
			},
		}
		realEngine := polengine.New()
		actSvc := actions.NewService(actions.Config{
			Snapshots: snapshot.NewService(snapshot.Config{Clock: clk}),
			Policy:    realEngine,
			Approvals: ports.AllowAllApprovals{},
			Audit:     actions.NewMemoryAuditRecorder(),
			Vault:     vault,
			Clock:     clk,
		})

		tgt := actions.Target{
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			RunID:          "run-loop-secret",
			Origin:         "person",
			Mode:           ports.PolicyModeFull,
			BrowserID:      sess.ID(),
			BrowserSession: sess,
		}
		snap, err := actSvc.CaptureSnapshot(ctx, tgt, snapshot.Options{})
		if err != nil {
			t.Fatalf("CaptureSnapshot: %v", err)
		}
		pwRef := snap.Nodes[0].Ref

		tools := loop.NewToolRegistry()
		if err := actSvc.RegisterTools(tools, func(context.Context, loop.ToolContext) (actions.Target, error) {
			return tgt, nil
		}); err != nil {
			t.Fatalf("RegisterTools: %v", err)
		}

		// Verify advertised browser_type schema does NOT expose bare "secret" key (which engine hard-blocks)
		// and DOES expose "secret_ref".
		var typeSpec ports.ToolSpec
		for _, sp := range tools.Specs() {
			if sp.Name == actions.ToolBrowserType {
				typeSpec = sp
			}
		}
		var schemaObj struct {
			Properties map[string]any `json:"properties"`
		}
		if err := json.Unmarshal(typeSpec.InputSchema, &schemaObj); err != nil {
			t.Fatalf("unmarshal browser_type schema: %v", err)
		}
		if _, hasBareSecret := schemaObj.Properties["secret"]; hasBareSecret {
			t.Fatalf("browser_type schema must NOT advertise bare 'secret' arg (hard-blocked by policy.Engine)")
		}
		if _, hasSecretRef := schemaObj.Properties["secret_ref"]; !hasSecretRef {
			t.Fatalf("browser_type schema must advertise 'secret_ref'")
		}

		// Run real loop.Runner + real *polengine.Engine invoking browser_type with BOTH advertised forms:
		// 1) {"ref": pwRef, "secret_ref": "secret:crm_password"}
		// 2) {"ref": pwRef, "text": "{{secret:crm_password}}"}
		drv := enginefake.New(enginefake.WithCatalog(&enginefake.Catalog{
			Models: []ports.ModelInfo{{
				ID:            "fake-1",
				DisplayName:   "Fake 1",
				ToolCalls:     true,
				ContextWindow: 128000,
			}},
			Scripts: []enginefake.Script{{
				Name:  "secret-login",
				Match: enginefake.ScriptMatch{Prompt: "log in"},
				Steps: []enginefake.ScriptStep{
					{
						ToolCalls: []enginefake.ScriptToolCall{{
							ID:        "call-1",
							Name:      actions.ToolBrowserType,
							Arguments: json.RawMessage(fmt.Sprintf(`{"ref":%q,"secret_ref":"secret:crm_password"}`, pwRef)),
						}},
					},
					{
						ToolCalls: []enginefake.ScriptToolCall{{
							ID:        "call-2",
							Name:      actions.ToolBrowserType,
							Arguments: json.RawMessage(fmt.Sprintf(`{"ref":%q,"text":"{{secret:crm_password}}"}`, pwRef)),
						}},
					},
					{
						Text: "Signed in cleanly.",
					},
				},
			}},
		}))
		engReg := registry.New()
		if err := engReg.RegisterDriver("fake", drv); err != nil {
			t.Fatalf("engReg.RegisterDriver: %v", err)
		}
		lg := openTestEventLog(t, clk)
		runner, err := loop.NewRunner(loop.RunnerConfig{
			Events:    lg,
			Tools:     tools,
			Policy:    realEngine,
			Approvals: ports.AllowAllApprovals{},
			Audit:     loop.NewMemoryAuditRecorder(),
			Registry:  engReg,
			Clock:     clk,
		})
		if err != nil {
			t.Fatalf("loop.NewRunner: %v", err)
		}

		runRes, err := runner.Execute(ctx, &loop.Run{
			ID:             "run-loop-secret",
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			ConversationID: testConvOne,
			Origin:         "person",
			PolicyMode:     ports.PolicyModeFull,
			Models:         registry.ModelRoles{Main: registry.ModelRef{Engine: "fake", Model: "fake-1"}},
			History:        []ports.Message{{Role: ports.RoleUser, Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "log in"}}}},
		})
		if err != nil || runRes.Status != loop.StatusDone {
			t.Fatalf("runner.Execute failed: res=%+v err=%v", runRes, err)
		}
		if sess.typeCount.Load() != 2 {
			t.Fatalf("expected both advertised secret forms to succeed through loop.Runner + policy.Engine, typeCount=%d", sess.typeCount.Load())
		}
		if sess.lastTyped != "LOOP_VAULT_PASSWORD_42" || !sess.lastTypedSecret {
			t.Fatalf("unexpected typed payload: match=%v secret=%v", sess.lastTyped == "LOOP_VAULT_PASSWORD_42", sess.lastTypedSecret)
		}
	})

	t.Run("5_MismatchedTargetAndSessionIDsPreserveRouterContextAndDeleteBrowserCleanup", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 17, 0, 0, 0, time.UTC))

		concreteSess := newCRMFixtureSession("pw-concrete-sess-99", ports.BrowserBackendPlaywrightMCP, "e3")
		backend := &recordingBackend{
			kind: ports.BrowserBackendPlaywrightMCP,
			openFn: func(context.Context, ports.BrowserOpenRequest) (ports.BrowserSession, error) {
				return concreteSess, nil
			},
		}
		router := &recordingRouter{
			resolve: func(context.Context, ports.RouteRequest) (ports.RouteDecision, error) {
				return ports.RouteDecision{
					BackendKind: ports.BrowserBackendPlaywrightMCP,
					Tier:        ports.BrowserTierStateless,
					Mode:        ports.BrowserRoutingModeAuto,
				}, nil
			},
		}
		actSvc := actions.NewService(actions.Config{
			Snapshots: snapshot.NewService(snapshot.Config{Clock: clk}),
			Policy:    polengine.New(),
			Audit:     actions.NewMemoryAuditRecorder(),
			Router:    router,
			Backends: map[ports.BrowserBackendKind]ports.BrowserBackend{
				ports.BrowserBackendPlaywrightMCP: backend,
			},
			Clock: clk,
		})

		logicalTgt := actions.Target{
			AccountID: testAcctAcme,
			BotID:     testBotAtlas,
			RunID:     "run-alias",
			Origin:    "person",
			Mode:      ports.PolicyModeFull,
			BrowserID: "bot-atlas-logical", // DIFFERENT from concreteSess.ID() ("pw-concrete-sess-99")!
		}

		if _, err := actSvc.Navigate(ctx, logicalTgt, actions.NavigateRequest{URL: "https://hugo.localtest.me/fake/sites/crm"}); err != nil {
			t.Fatalf("Navigate: %v", err)
		}
		snap, err := actSvc.CaptureSnapshot(ctx, logicalTgt, snapshot.Options{})
		if err != nil {
			t.Fatalf("CaptureSnapshot: %v", err)
		}
		expNode, ok := snap.FindByRoleAndName("button", "Export CSV")
		if !ok {
			t.Fatalf("missing Export CSV node")
		}
		if _, err := actSvc.Click(ctx, logicalTgt, actions.ClickRequest{Ref: expNode.Ref}); err != nil {
			t.Fatalf("Click via logical BrowserID: %v", err)
		}

		// Router MUST have received the live cached URL on both CaptureSnapshot and Click!
		router.mu.Lock()
		reqs := slices.Clone(router.reqs)
		router.mu.Unlock()
		if len(reqs) < 3 {
			t.Fatalf("expected >= 3 router calls, got %d", len(reqs))
		}
		for i := 1; i < len(reqs); i++ {
			if reqs[i].URL != "https://hugo.localtest.me/fake/sites/crm" {
				t.Fatalf("router call %d got URL=%q, want cached %q", i, reqs[i].URL, "https://hugo.localtest.me/fake/sites/crm")
			}
		}

		// DeleteBrowser using logical BrowserID MUST close concreteSess and wipe refs under BOTH IDs.
		actSvc.DeleteBrowser("bot-atlas-logical")
		if concreteSess.closeCount.Load() != 1 {
			t.Fatalf("DeleteBrowser closeCount = %d, want 1", concreteSess.closeCount.Load())
		}
		if actSvc.Snapshots().Refs("bot-atlas-logical").LiveCount() != 0 || actSvc.Snapshots().Refs("pw-concrete-sess-99").LiveCount() != 0 {
			t.Fatalf("expected all snapshot refs cleared under both logical and concrete IDs")
		}
		if _, err := actSvc.Click(ctx, logicalTgt, actions.ClickRequest{Ref: expNode.Ref}); !snapshot.IsStaleRef(err) {
			t.Fatalf("Click after DeleteBrowser = %v, want StaleRefError", err)
		}
	})

	t.Run("6_BlocklistCoversObfuscatedIPsRedirectsAndWait", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 17, 0, 0, 0, time.UTC))

		sess := newCRMFixtureSession("sess-blocklist", ports.BrowserBackendPlaywrightMCP, "e3")
		auditRec := actions.NewMemoryAuditRecorder()
		actSvc := actions.NewService(actions.Config{
			Snapshots: snapshot.NewService(snapshot.Config{Clock: clk}),
			Policy:    polengine.New(),
			Audit:     auditRec,
			Clock:     clk,
		})
		tgt := actions.Target{
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			RunID:          "run-blocklist",
			Origin:         "person",
			Mode:           ports.PolicyModeFull,
			BrowserID:      sess.ID(),
			BrowserSession: sess,
		}

		// 6a. Multi-part / octal / hex IPv4, 0.0.0.0, [::], and instance-data.ec2.internal MUST all be blocked.
		blockedURLs := []string{
			"http://169.254.43518/latest/meta-data/",
			"http://169.16689662/latest/meta-data/",
			"http://2852039166/latest/meta-data/",
			"http://0251.0376.0251.0376/latest/meta-data/",
			"http://0xa9.0xfe.0xa9.0xfe/latest/meta-data/",
			"http://0251.254.0xa9fe/latest/meta-data/",
			"http://0.0.0.0:8080/admin",
			"http://0/admin",
			"http://[::]:8080/admin",
			"http://instance-data.ec2.internal/latest/meta-data/",
			"http://sub.instance-data.ec2.internal/latest/meta-data/",
		}
		for _, u := range blockedURLs {
			if _, err := actSvc.Navigate(ctx, tgt, actions.NavigateRequest{URL: u}); !errors.Is(err, actions.ErrSiteBlocked) {
				t.Fatalf("Navigate(%q) = %v, want ErrSiteBlocked", u, err)
			}
		}

		// 6b. Wait MUST enforce blocklist on currentURL!
		blockedWaitTgt := tgt
		blockedWaitTgt.CurrentURL = "http://0251.0376.0251.0376/latest/meta-data/"
		if _, err := actSvc.Wait(ctx, blockedWaitTgt, actions.WaitRequest{MS: 5}); !errors.Is(err, actions.ErrSiteBlocked) {
			t.Fatalf("Wait(blocked currentURL) = %v, want ErrSiteBlocked", err)
		}

		// 6c. Post-navigation redirect to blocked metadata URL in Navigate MUST close session, clear state, and audit!
		sess.mu.Lock()
		sess.navOverrideURL = "http://169.254.169.254/latest/meta-data/iam/"
		sess.navHistory = nil
		sess.mu.Unlock()
		beforeClose := sess.closeCount.Load()
		beforeAudit := len(auditRec.Entries())
		if _, err := actSvc.Navigate(ctx, tgt, actions.NavigateRequest{URL: "https://redirector.acme.test/hop"}); !errors.Is(err, actions.ErrSiteBlocked) {
			t.Fatalf("Navigate(redirect to metadata) = %v, want ErrSiteBlocked", err)
		}
		sess.mu.Lock()
		gotHistory := slices.Clone(sess.navHistory)
		sess.navOverrideURL = ""
		sess.mu.Unlock()
		if sess.closeCount.Load() != beforeClose+1 {
			t.Fatalf("expected sess.Close() on blocked redirect, closeCount=%d want %d", sess.closeCount.Load(), beforeClose+1)
		}
		if slices.Contains(gotHistory, "about:blank") {
			t.Fatalf("must not attempt about:blank navigation on BrowserSession (blocked by IsSensitiveBrowserURL), history=%v", gotHistory)
		}
		if entries := auditRec.Entries(); len(entries) <= beforeAudit || entries[len(entries)-1].Outcome != "blocked" {
			t.Fatalf("expected blocked audit entry for post-navigation redirect, entries=%+v", entries)
		}

		// 6d. Post-capture redirect to blocked URL in CaptureSnapshot MUST close session, clear state, and audit!
		sess.mu.Lock()
		sess.currentURL = "http://instance-data.ec2.internal/latest/meta-data/"
		sess.navHistory = nil
		sess.mu.Unlock()
		beforeSnapClose := sess.closeCount.Load()
		snapTgt := tgt
		snapTgt.CurrentURL = "https://safe.acme.test/page"
		if _, err := actSvc.CaptureSnapshot(ctx, snapTgt, snapshot.Options{}); !errors.Is(err, actions.ErrSiteBlocked) {
			t.Fatalf("CaptureSnapshot(live page redirected to blocked host) = %v, want ErrSiteBlocked", err)
		}
		sess.mu.Lock()
		gotSnapHist := slices.Clone(sess.navHistory)
		sess.mu.Unlock()
		if sess.closeCount.Load() != beforeSnapClose+1 {
			t.Fatalf("expected CaptureSnapshot to call sess.Close(), closeCount=%d want %d", sess.closeCount.Load(), beforeSnapClose+1)
		}
		if slices.Contains(gotSnapHist, "about:blank") {
			t.Fatalf("CaptureSnapshot must not attempt about:blank navigation on BrowserSession, history=%v", gotSnapHist)
		}
	})

	t.Run("7_StaleRefsInCDPPressSessionPressWaitAndCDPUpload", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 17, 0, 0, 0, time.UTC))

		// 7a. BrowserSession Press with req.Ref checks ref via Wait -> ErrUnknownElementRef becomes StaleRefError.
		sess := newCRMFixtureSession("sess-stale-press", ports.BrowserBackendPlaywrightMCP, "e3")
		actSvc := actions.NewService(actions.Config{
			Snapshots: snapshot.NewService(snapshot.Config{Clock: clk}),
			Policy:    polengine.New(),
			Audit:     actions.NewMemoryAuditRecorder(),
			Clock:     clk,
		})
		tgt := actions.Target{
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			RunID:          "run-stale",
			Origin:         "person",
			Mode:           ports.PolicyModeFull,
			BrowserID:      sess.ID(),
			BrowserSession: sess,
		}
		snap, err := actSvc.CaptureSnapshot(ctx, tgt, snapshot.Options{})
		if err != nil {
			t.Fatalf("CaptureSnapshot: %v", err)
		}
		btnNode, _ := snap.FindByRoleAndName("button", "Export CSV")

		sess.mu.Lock()
		sess.waitErr = ports.ErrUnknownElementRef
		sess.mu.Unlock()
		if _, err := actSvc.Press(ctx, tgt, actions.PressRequest{Key: "Enter", Ref: btnNode.Ref}); !snapshot.IsStaleRef(err) {
			t.Fatalf("Press(BrowserSession stale ref) = %v, want StaleRefError", err)
		}
		if sess.pressCount.Load() != 0 {
			t.Fatalf("Press dispatched despite stale ref! pressCount=%d", sess.pressCount.Load())
		}

		// 7b. BrowserSession Wait surfaces ErrUnknownElementRef as StaleRefError AND rejects already-stale RefStore refs.
		if _, err := actSvc.Wait(ctx, tgt, actions.WaitRequest{Ref: btnNode.Ref}); !snapshot.IsStaleRef(err) {
			t.Fatalf("Wait(BrowserSession ErrUnknownElementRef) = %v, want StaleRefError", err)
		}
		if _, err := actSvc.Wait(ctx, tgt, actions.WaitRequest{Ref: "e999"}); !snapshot.IsStaleRef(err) {
			t.Fatalf("Wait(unknown ref e999) = %v, want StaleRefError", err)
		}

		// 7c. cdpPress with BackendNodeID == 0 returns StaleRefError.
		cdpZero := &fakeCDPRunner{id: "cdp-zero"}
		zeroBatch := actSvc.Snapshots().Refs("cdp-zero").BeginSnapshot()
		zeroRef := zeroBatch.Assign(snapshot.RefTarget{Role: "button", Name: "Submit", BackendNodeID: 0})
		zeroBatch.Commit()
		cdpTgt := actions.Target{
			AccountID:  testAcctAcme,
			BotID:      testBotAtlas,
			RunID:      "run-cdp-stale",
			Origin:     "person",
			Mode:       ports.PolicyModeFull,
			BrowserID:  "cdp-zero",
			CDPSession: cdpZero,
			CurrentURL: "https://crm.acme.test/app",
		}
		if _, err := actSvc.Press(ctx, cdpTgt, actions.PressRequest{Key: "Enter", Ref: zeroRef}); !snapshot.IsStaleRef(err) {
			t.Fatalf("cdpPress(BackendNodeID==0) = %v, want StaleRefError", err)
		}

		// 7d. cdpPress and cdpUpload return StaleRefError on detached-node CDP error.
		cdpDetached := &fakeCDPRunner{
			id: "cdp-detached",
			runFn: func(context.Context, ...chromedp.Action[chromedp.Void]) error {
				return errors.New("Could not find node with given id (-32000)")
			},
		}
		detBatch := actSvc.Snapshots().Refs("cdp-detached").BeginSnapshot()
		detBtnRef := detBatch.Assign(snapshot.RefTarget{Role: "button", Name: "Submit", BackendNodeID: 42})
		detFileRef := detBatch.Assign(snapshot.RefTarget{Role: "textbox", Name: "File", BackendNodeID: 43})
		detBatch.Commit()
		cdpDetTgt := cdpTgt
		cdpDetTgt.BrowserID = "cdp-detached"
		cdpDetTgt.CDPSession = cdpDetached
		if _, err := actSvc.Press(ctx, cdpDetTgt, actions.PressRequest{Key: "Enter", Ref: detBtnRef}); !snapshot.IsStaleRef(err) {
			t.Fatalf("cdpPress(detached node) = %v, want StaleRefError", err)
		}
		if _, err := actSvc.Upload(ctx, cdpDetTgt, actions.UploadRequest{Ref: detFileRef, Paths: []string{"/tmp/a.csv"}}); !snapshot.IsStaleRef(err) {
			t.Fatalf("cdpUpload(detached node) = %v, want StaleRefError", err)
		}
	})

	t.Run("8_OpenOrGetSessionRaceAndDeleteDuringOpen", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 17, 0, 0, 0, time.UTC))

		// 8a. Concurrent openOrGetSession race: duplicate session MUST be closed, single winner cached.
		var createdMu sync.Mutex
		var created []*crmFixtureSession
		gate := make(chan struct{})
		var arrived atomic.Int64

		backend := &recordingBackend{
			kind: ports.BrowserBackendPlaywrightMCP,
			openFn: func(context.Context, ports.BrowserOpenRequest) (ports.BrowserSession, error) {
				if arrived.Add(1) == 2 {
					close(gate)
				}
				<-gate
				createdMu.Lock()
				s := newCRMFixtureSession(fmt.Sprintf("race-sess-%d", len(created)+1), ports.BrowserBackendPlaywrightMCP, "e3")
				created = append(created, s)
				createdMu.Unlock()
				return s, nil
			},
		}
		router := &recordingRouter{
			resolve: func(context.Context, ports.RouteRequest) (ports.RouteDecision, error) {
				return ports.RouteDecision{BackendKind: ports.BrowserBackendPlaywrightMCP, Mode: ports.BrowserRoutingModeAuto}, nil
			},
		}
		actSvc := actions.NewService(actions.Config{
			Snapshots: snapshot.NewService(snapshot.Config{Clock: clk}),
			Policy:    polengine.New(),
			Audit:     actions.NewMemoryAuditRecorder(),
			Router:    router,
			Backends:  map[ports.BrowserBackendKind]ports.BrowserBackend{ports.BrowserBackendPlaywrightMCP: backend},
			Clock:     clk,
		})
		tgt := actions.Target{
			AccountID: testAcctAcme,
			BotID:     testBotAtlas,
			RunID:     "run-open-race",
			Origin:    "person",
			Mode:      ports.PolicyModeFull,
			BrowserID: "bot-race",
		}

		var wg sync.WaitGroup
		errs := make(chan error, 2)
		for range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, err := actSvc.Navigate(ctx, tgt, actions.NavigateRequest{URL: "https://hugo.localtest.me/fake/sites/crm"})
				errs <- err
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("concurrent Navigate failed: %v", err)
			}
		}

		createdMu.Lock()
		nCreated := len(created)
		var totalClosed int64
		for _, s := range created {
			totalClosed += s.closeCount.Load()
		}
		createdMu.Unlock()
		if nCreated != 2 || totalClosed != 1 {
			t.Fatalf("expected 2 opened sessions with 1 duplicate closed, got created=%d closed=%d", nCreated, totalClosed)
		}

		// 8b. DeleteBrowser racing during Backend.Open closes the newly opened session and returns ErrBrowserSessionClosed.
		openStarted := make(chan struct{})
		releaseOpen := make(chan struct{})
		var zombieSess *crmFixtureSession
		delBackend := &recordingBackend{
			kind: ports.BrowserBackendPlaywrightMCP,
			openFn: func(context.Context, ports.BrowserOpenRequest) (ports.BrowserSession, error) {
				close(openStarted)
				<-releaseOpen
				zombieSess = newCRMFixtureSession("zombie-sess", ports.BrowserBackendPlaywrightMCP, "e3")
				return zombieSess, nil
			},
		}
		delSvc := actions.NewService(actions.Config{
			Snapshots: snapshot.NewService(snapshot.Config{Clock: clk}),
			Policy:    polengine.New(),
			Audit:     actions.NewMemoryAuditRecorder(),
			Router:    router,
			Backends:  map[ports.BrowserBackendKind]ports.BrowserBackend{ports.BrowserBackendPlaywrightMCP: delBackend},
			Clock:     clk,
		})
		delTgt := tgt
		delTgt.BrowserID = "bot-del-race"
		done := make(chan error, 1)
		go func() {
			_, err := delSvc.Navigate(ctx, delTgt, actions.NavigateRequest{URL: "https://hugo.localtest.me/fake/sites/crm"})
			done <- err
		}()
		<-openStarted
		delSvc.DeleteBrowser("bot-del-race")
		close(releaseOpen)
		if err := <-done; !errors.Is(err, ports.ErrBrowserSessionClosed) {
			t.Fatalf("Navigate racing DeleteBrowser = %v, want ErrBrowserSessionClosed", err)
		}
		if zombieSess == nil || zombieSess.closeCount.Load() != 1 {
			t.Fatalf("expected newly opened session to be closed immediately after concurrent DeleteBrowser")
		}
	})

	t.Run("9_TelemetryNilSafetyLoggerFallbackStepAttrAndNoDoubleCount", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 17, 0, 0, 0, time.UTC))

		// 9a. Partial telemetry.Providers with nil TracerProvider & nil MeterProvider must NOT panic,
		// and Logger must fall back to cfg.Telemetry.Logger.
		var logBuf bytes.Buffer
		telLogger := telemetry.NewLogger("hugod", telemetry.WithLogOutput(&logBuf), telemetry.WithDisableOTelLogBridge())
		sess := newCRMFixtureSession("sess-tel-nil", ports.BrowserBackendPlaywrightMCP, "e3")
		nilTelSvc := actions.NewService(actions.Config{
			Snapshots: snapshot.NewService(snapshot.Config{Clock: clk}),
			Policy:    polengine.New(),
			Audit:     actions.NewMemoryAuditRecorder(),
			Telemetry: &telemetry.Providers{
				TracerProvider: nil,
				MeterProvider:  nil,
				Logger:         telLogger,
			},
			Clock: clk,
		})
		tgt := actions.Target{
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			RunID:          "run-tel",
			Origin:         "person",
			Mode:           ports.PolicyModeFull,
			BrowserID:      sess.ID(),
			BrowserSession: sess,
		}
		if _, err := nilTelSvc.Navigate(ctx, tgt, actions.NavigateRequest{URL: "https://hugo.localtest.me/fake/sites/crm"}); err != nil {
			t.Fatalf("Navigate with nil TracerProvider/MeterProvider: %v", err)
		}
		if !strings.Contains(logBuf.String(), "brw.brw_actions") {
			t.Fatalf("expected fallback to cfg.Telemetry.Logger, got logs=%q", logBuf.String())
		}

		// 9b. hugo.policy.decisions MUST include `step` attribute and MUST NOT double-count when
		// paired with *policyengine.Engine (which already emits hugo.policy.decisions).
		reader := sdkmetric.NewManualReader()
		mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
		defer func() { _ = mp.Shutdown(context.Background()) }()
		inst, err := telemetry.NewInstruments(mp.Meter(telemetry.InstrumentationName))
		if err != nil {
			t.Fatalf("telemetry.NewInstruments: %v", err)
		}
		providers := &telemetry.Providers{
			MeterProvider: mp,
			Instruments:   inst,
			Logger:        telLogger,
		}
		eng := polengine.New(polengine.WithTelemetry(providers))
		metSvc := actions.NewService(actions.Config{
			Snapshots: snapshot.NewService(snapshot.Config{Clock: clk}),
			Policy:    eng,
			Audit:     actions.NewMemoryAuditRecorder(),
			Telemetry: providers,
			Clock:     clk,
		})

		// 1 allowed Navigate (emitted once by *polengine.Engine) + 1 blocked Navigate (emitted once by Service.recordBlockedSite) = 2 total!
		if _, err := metSvc.Navigate(ctx, tgt, actions.NavigateRequest{URL: "https://hugo.localtest.me/fake/sites/crm"}); err != nil {
			t.Fatalf("allowed Navigate: %v", err)
		}
		if _, err := metSvc.Navigate(ctx, tgt, actions.NavigateRequest{URL: "https://chase.com/login"}); !errors.Is(err, actions.ErrSiteBlocked) {
			t.Fatalf("blocked Navigate = %v, want ErrSiteBlocked", err)
		}

		var rm metricdata.ResourceMetrics
		if err := reader.Collect(ctx, &rm); err != nil {
			t.Fatalf("Collect metrics: %v", err)
		}
		var total int64
		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				if m.Name != telemetry.MetricPolicyDecisions {
					continue
				}
				sum, ok := m.Data.(metricdata.Sum[int64])
				if !ok {
					t.Fatalf("unexpected metric data type %T", m.Data)
				}
				for _, dp := range sum.DataPoints {
					total += dp.Value
					if _, hasStep := dp.Attributes.Value("step"); !hasStep {
						t.Fatalf("hugo.policy.decisions data point missing required 'step' attribute: %+v", dp.Attributes)
					}
				}
			}
		}
		if total != 2 {
			t.Fatalf("hugo.policy.decisions count = %d, want 2 (no double-counting)", total)
		}
	})

	t.Run("10_ScrubErrorWithCoversURLEncodedBase64AndJSONEscapedWithoutScrubber", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 17, 0, 0, 0, time.UTC))

		secretVal := `P@ss/w0rd&"<secret>+1=2`
		sess := newCRMFixtureSession("sess-scrub-nil", ports.BrowserBackendPlaywrightMCP, "e3")
		sess.currentURL = "https://crm.acme.test/login"
		sess.nodes = []ports.BrowserNode{
			{Ref: "e1", Role: "textbox", Name: "Password", Sensitive: true},
		}

		vault := &stubVault{
			credentials: map[string]ports.ResolvedCredential{
				"crm_password": {
					Meta:    ports.CredentialMeta{ID: "cred_scrub", Name: "crm_password"},
					Payload: map[string]string{"password": secretVal},
				},
			},
		}
		// Explicitly pass Scrubber: nil!
		actSvc := actions.NewService(actions.Config{
			Snapshots: snapshot.NewService(snapshot.Config{Clock: clk}),
			Policy:    polengine.New(),
			Approvals: ports.AllowAllApprovals{},
			Audit:     actions.NewMemoryAuditRecorder(),
			Vault:     vault,
			Scrubber:  nil,
			Clock:     clk,
		})
		tgt := actions.Target{
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			RunID:          "run-scrub-nil",
			Origin:         "person",
			Mode:           ports.PolicyModeFull,
			BrowserID:      sess.ID(),
			BrowserSession: sess,
		}
		snap, err := actSvc.CaptureSnapshot(ctx, tgt, snapshot.Options{})
		if err != nil {
			t.Fatalf("CaptureSnapshot: %v", err)
		}
		pwRef := snap.Nodes[0].Ref

		jsonBytes, _ := json.Marshal(secretVal)
		jsonEscaped := string(jsonBytes[1 : len(jsonBytes)-1])
		variants := []struct {
			name string
			val  string
		}{
			{"raw", secretVal},
			{"query_escaped", url.QueryEscape(secretVal)},
			{"path_escaped", url.PathEscape(secretVal)},
			{"b64_std", base64.StdEncoding.EncodeToString([]byte(secretVal))},
			{"b64_raw_std", base64.RawStdEncoding.EncodeToString([]byte(secretVal))},
			{"b64_url", base64.URLEncoding.EncodeToString([]byte(secretVal))},
			{"json_escaped", jsonEscaped},
		}
		for _, tc := range variants {
			sess.mu.Lock()
			sess.typeErr = fmt.Errorf("backend error leaking %s variant: %s", tc.name, tc.val)
			sess.mu.Unlock()
			_, err := actSvc.Type(ctx, tgt, actions.TypeRequest{
				Ref:       pwRef,
				SecretRef: "secret:crm_password",
			})
			if err == nil {
				t.Fatalf("variant %s: expected error", tc.name)
			}
			if !strings.Contains(err.Error(), "backend error leaking") {
				t.Fatalf("variant %s: did not reach backend Type dispatch, got %v", tc.name, err)
			}
			if !strings.Contains(err.Error(), "[REDACTED]") {
				t.Fatalf("variant %s: expected [REDACTED] marker in scrubbed error, got %q", tc.name, err.Error())
			}
			if strings.Contains(err.Error(), tc.val) {
				t.Fatalf("variant %s leaked in error with Scrubber==nil: %q", tc.name, err.Error())
			}
		}
	})

	t.Run("11_WaitClampedMaxWaitDurationCompletesWithoutDeadlineExceeded", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 17, 0, 0, 0, time.UTC))

		sess := newCRMFixtureSession("sess-wait-clamp", ports.BrowserBackendPlaywrightMCP, "e3")
		actSvc := actions.NewService(actions.Config{
			Snapshots:       snapshot.NewService(snapshot.Config{Clock: clk}),
			Policy:          polengine.New(),
			Audit:           actions.NewMemoryAuditRecorder(),
			MaxWaitDuration: 25 * time.Millisecond,
			Clock:           clk,
		})
		tgt := actions.Target{
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			RunID:          "run-wait-clamp",
			Origin:         "person",
			Mode:           ports.PolicyModeFull,
			BrowserID:      sess.ID(),
			BrowserSession: sess,
			CurrentURL:     "https://hugo.localtest.me/fake/sites/crm",
		}

		// Repeat several times to prove zero timer/deadline race when MS >= MaxWaitDuration!
		for i := range 10 {
			res, err := actSvc.Wait(ctx, tgt, actions.WaitRequest{MS: 500})
			if err != nil {
				t.Fatalf("iteration %d: Wait(MS >= MaxWaitDuration) = %v, want nil", i, err)
			}
			if !res.OK {
				t.Fatalf("iteration %d: Wait result not OK: %+v", i, res)
			}
		}
	})
}

// --- Round-2 incremental Bugbot regression tests (all 5 defects) ---

func TestBugbotRound2Fixes(t *testing.T) {
	t.Run("1_AbortBlockedNavigationClosesCallerSuppliedSessionAndClearsState", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 17, 30, 0, 0, time.UTC))

		// Caller-supplied Target.BrowserSession (NOT opened via Service.router/backends).
		callerSess := newCRMFixtureSession("caller-supplied-sess-1", ports.BrowserBackendPlaywrightMCP, "e3")
		actSvc := actions.NewService(actions.Config{
			Snapshots: snapshot.NewService(snapshot.Config{Clock: clk}),
			Policy:    polengine.New(),
			Audit:     actions.NewMemoryAuditRecorder(),
			Clock:     clk,
		})
		tgt := actions.Target{
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			RunID:          "run-caller-abort",
			Origin:         "person",
			Mode:           ports.PolicyModeFull,
			BrowserID:      "bot-caller-alias",
			BrowserSession: callerSess,
		}

		// Prime valid snapshot refs and cached state first.
		snap, err := actSvc.CaptureSnapshot(ctx, tgt, snapshot.Options{})
		if err != nil {
			t.Fatalf("initial CaptureSnapshot: %v", err)
		}
		if len(snap.Nodes) == 0 {
			t.Fatalf("expected initial snapshot nodes")
		}

		// Simulate redirect to cloud metadata on Navigate.
		callerSess.mu.Lock()
		callerSess.navOverrideURL = "http://169.254.169.254/latest/meta-data/"
		callerSess.navHistory = nil
		callerSess.mu.Unlock()
		if _, err := actSvc.Navigate(ctx, tgt, actions.NavigateRequest{URL: "https://ok.acme.test/hop"}); !errors.Is(err, actions.ErrSiteBlocked) {
			t.Fatalf("Navigate(blocked redirect) = %v, want ErrSiteBlocked", err)
		}
		if callerSess.closeCount.Load() != 1 {
			t.Fatalf("caller-supplied session closeCount = %d, want 1", callerSess.closeCount.Load())
		}
		callerSess.mu.Lock()
		hist := slices.Clone(callerSess.navHistory)
		callerSess.mu.Unlock()
		if slices.Contains(hist, "about:blank") {
			t.Fatalf("must not attempt Navigate(about:blank), history=%v", hist)
		}
		if actSvc.Snapshots().Refs(callerSess.ID()).LiveCount() != 0 || actSvc.Snapshots().Refs("bot-caller-alias").LiveCount() != 0 {
			t.Fatalf("expected all snapshot refs purged for both session and logical alias IDs")
		}
	})

	t.Run("2_AliasBindingIsStrictlyOneToOneNoCrossSessionRefOrStateLeak", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 17, 30, 0, 0, time.UTC))

		sess1 := newCRMFixtureSession("concrete-sess-1", ports.BrowserBackendPlaywrightMCP, "e3")
		sess1.currentURL = "https://crm-one.acme.test/leads"
		sess2 := newCRMFixtureSession("concrete-sess-2", ports.BrowserBackendBrowserbaseMCP, "e9")
		sess2.currentURL = "https://crm-two.acme.test/dashboard"

		router := &recordingRouter{
			resolve: func(_ context.Context, _ ports.RouteRequest) (ports.RouteDecision, error) {
				return ports.RouteDecision{
					BackendKind: ports.BrowserBackendPlaywrightMCP,
					Tier:        ports.BrowserTierStateless,
					Mode:        ports.BrowserRoutingModeAuto,
				}, nil
			},
		}
		actSvc := actions.NewService(actions.Config{
			Snapshots: snapshot.NewService(snapshot.Config{Clock: clk}),
			Policy:    polengine.New(),
			Audit:     actions.NewMemoryAuditRecorder(),
			Router:    router,
			Clock:     clk,
		})

		// First bind logical "bot-failover" -> sess1 and capture a snapshot.
		tgt1 := actions.Target{
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			RunID:          "run-1to1",
			Origin:         "person",
			Mode:           ports.PolicyModeFull,
			BrowserID:      "bot-failover",
			BrowserSession: sess1,
		}
		snap1, err := actSvc.CaptureSnapshot(ctx, tgt1, snapshot.Options{})
		if err != nil {
			t.Fatalf("CaptureSnapshot(sess1): %v", err)
		}
		exp1, ok := snap1.FindByRoleAndName("button", "Export CSV")
		if !ok {
			t.Fatalf("missing Export CSV in snap1")
		}

		// Now switch the SAME logical BrowserID "bot-failover" to a replacement concrete session sess2!
		tgt2 := tgt1
		tgt2.BrowserSession = sess2
		// Clicking sess1's ref on sess2 MUST fail with StaleRefError (zero cross-session ref leakage!).
		if _, err := actSvc.Click(ctx, tgt2, actions.ClickRequest{Ref: exp1.Ref}); !snapshot.IsStaleRef(err) {
			t.Fatalf("Click(sess2 with sess1 ref %q) = %v, want StaleRefError", exp1.Ref, err)
		}
		if sess2.clickCount.Load() != 0 {
			t.Fatalf("sess2 clicked stale ref from sess1! clickCount=%d", sess2.clickCount.Load())
		}

		// After binding sess2, navigating/capturing on sess2 MUST NOT leak sess1's URL or overwrite sess1's refs.
		router.mu.Lock()
		router.reqs = nil
		router.mu.Unlock()
		if _, err := actSvc.CaptureSnapshot(ctx, tgt2, snapshot.Options{}); err != nil {
			t.Fatalf("CaptureSnapshot(sess2): %v", err)
		}
		router.mu.Lock()
		reqs := slices.Clone(router.reqs)
		router.mu.Unlock()
		if len(reqs) == 0 || reqs[0].URL == "https://crm-one.acme.test/leads" {
			t.Fatalf("superseded sess1 URL leaked into sess2 router request: %+v", reqs)
		}
	})

	t.Run("3_UntrustedButtonLabelNeverSuppressesPageFieldNamesOrEntersMetadata", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 17, 30, 0, 0, time.UTC))

		// 3a. Direct PageInfo check: untrusted buttonHint MUST NOT populate ButtonLabel, MUST NOT
		// enter PolicyRequest.Metadata, and MUST NOT suppress pageFieldNames (CredentialChange).
		piNoRef := actions.BuildPageInfo(
			"https://crm.acme.test/account",
			nil,
			"Next", // untrusted model-supplied hint
			[]string{"Current Password", "New Password"},
			false,
		)
		if piNoRef.ButtonLabel != "" {
			t.Fatalf("untrusted buttonHint populated ButtonLabel = %q, want empty", piNoRef.ButtonLabel)
		}
		if _, hasMetaBtn := piNoRef.Metadata()["button_label"]; hasMetaBtn {
			t.Fatalf("untrusted buttonHint leaked into Metadata: %+v", piNoRef.Metadata())
		}
		pressCall := ports.ToolCall{Name: actions.ToolBrowserPress, Arguments: json.RawMessage(`{"key":"Enter"}`)}
		pressAnn := &ports.ToolAnnotations{ReadOnlyHint: false}
		if gotKind := piNoRef.Classify(pressCall, pressAnn); gotKind != ports.ActionKindCredentialChange {
			t.Fatalf("Classify(Enter with untrusted Next hint on password page) = %q, want %q", gotKind, ports.ActionKindCredentialChange)
		}

		// 3b. Unlabeled icon button ref (target.Name == "") with untrusted hint still preserves pageFieldNames.
		unlabeledBtn := &snapshot.RefTarget{Ref: "e1", Role: "button", Name: ""}
		piUnlabeled := actions.BuildPageInfo(
			"https://crm.acme.test/account",
			unlabeledBtn,
			"Refresh",
			[]string{"Password"},
			false,
		)
		if piUnlabeled.ButtonLabel != "" {
			t.Fatalf("unlabeled button got untrusted ButtonLabel = %q, want empty", piUnlabeled.ButtonLabel)
		}
		clickCall := ports.ToolCall{Name: actions.ToolBrowserClick, Arguments: json.RawMessage(`{"ref":"e1"}`)}
		if gotKind := piUnlabeled.Classify(clickCall, pressAnn); gotKind != ports.ActionKindCredentialChange {
			t.Fatalf("Classify(unlabeled button on password page) = %q, want %q", gotKind, ports.ActionKindCredentialChange)
		}

		// 3c. Untrusted stricter hint ("Pay $99") STILL monotonically escalates Classify without polluting ButtonLabel.
		piEscalate := actions.BuildPageInfo("https://shop.acme.test/step", nil, "Pay $99", nil, false)
		if piEscalate.ButtonLabel != "" {
			t.Fatalf("ButtonLabel = %q, want empty for untrusted hint", piEscalate.ButtonLabel)
		}
		if gotKind := piEscalate.Classify(clickCall, pressAnn); gotKind != ports.ActionKindPay {
			t.Fatalf("Classify(stricter untrusted Pay hint) = %q, want %q", gotKind, ports.ActionKindPay)
		}

		// 3d. End-to-end Press(key="Enter", button_label="Next") on a password page in PolicyModeFull
		// MUST classify as ActionKindCredentialChange, omit "Next" from Metadata, and Ask/Deny!
		sess := newCRMFixtureSession("sess-press-pw", ports.BrowserBackendPlaywrightMCP, "e3")
		sess.currentURL = "https://crm.acme.test/settings"
		sess.nodes = []ports.BrowserNode{
			{Ref: "e1", Role: "textbox", Name: "New Password", Sensitive: true},
		}
		polSpy := &spyPolicy{inner: polengine.New()}
		actSvc := actions.NewService(actions.Config{
			Snapshots: snapshot.NewService(snapshot.Config{Clock: clk}),
			Policy:    polSpy,
			Approvals: denyAllApprovals{},
			Audit:     actions.NewMemoryAuditRecorder(),
			Clock:     clk,
		})
		tgt := actions.Target{
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			RunID:          "run-press-pw",
			Origin:         "person",
			Mode:           ports.PolicyModeFull,
			BrowserID:      sess.ID(),
			BrowserSession: sess,
		}
		if _, err := actSvc.CaptureSnapshot(ctx, tgt, snapshot.Options{}); err != nil {
			t.Fatalf("CaptureSnapshot: %v", err)
		}
		if _, err := actSvc.Press(ctx, tgt, actions.PressRequest{Key: "Enter", ButtonLabel: "Next"}); !errors.Is(err, actions.ErrPolicyDenied) {
			t.Fatalf("Press(Enter with button_label=Next on password page) = %v, want ErrPolicyDenied", err)
		}
		if sess.pressCount.Load() != 0 {
			t.Fatalf("Press dispatched despite CredentialChange page! pressCount=%d", sess.pressCount.Load())
		}
		reqs := polSpy.Requests()
		if len(reqs) == 0 || reqs[0].Kind != ports.ActionKindCredentialChange {
			t.Fatalf("expected ActionKindCredentialChange, got %+v", reqs)
		}
		if gotBtn := reqs[0].Metadata["button_label"]; gotBtn != "" {
			t.Fatalf("untrusted button_label leaked into PolicyRequest.Metadata: %q", gotBtn)
		}
	})

	t.Run("4_CDPWaitVerifiesBackendNodeIDAndLiveDOMAttachment", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 17, 30, 0, 0, time.UTC))

		actSvc := actions.NewService(actions.Config{
			Snapshots: snapshot.NewService(snapshot.Config{Clock: clk}),
			Policy:    polengine.New(),
			Audit:     actions.NewMemoryAuditRecorder(),
			Clock:     clk,
		})

		// 4a. BackendNodeID <= 0 MUST return StaleRefError immediately (never return nil).
		cdpZero := &fakeCDPRunner{id: "cdp-wait-zero"}
		zb := actSvc.Snapshots().Refs("cdp-wait-zero").BeginSnapshot()
		zRef := zb.Assign(snapshot.RefTarget{Role: "button", Name: "Export", BackendNodeID: 0})
		zb.Commit()
		zTgt := actions.Target{
			AccountID:  testAcctAcme,
			BotID:      testBotAtlas,
			RunID:      "run-cdp-wait-zero",
			Origin:     "person",
			Mode:       ports.PolicyModeFull,
			BrowserID:  "cdp-wait-zero",
			CDPSession: cdpZero,
			CurrentURL: "https://crm.acme.test/app",
		}
		if _, err := actSvc.Wait(ctx, zTgt, actions.WaitRequest{Ref: zRef}); !snapshot.IsStaleRef(err) {
			t.Fatalf("cdpWait(BackendNodeID==0) = %v, want StaleRefError", err)
		}

		// 4b. Detached-node CDP error on dom.ResolveNode MUST return StaleRefError immediately.
		cdpDet := &fakeCDPRunner{
			id: "cdp-wait-det",
			runFn: func(context.Context, ...chromedp.Action[chromedp.Void]) error {
				return errors.New("Could not find node with given id (-32000)")
			},
		}
		db := actSvc.Snapshots().Refs("cdp-wait-det").BeginSnapshot()
		dRef := db.Assign(snapshot.RefTarget{Role: "button", Name: "Export", BackendNodeID: 77})
		db.Commit()
		dTgt := zTgt
		dTgt.BrowserID = "cdp-wait-det"
		dTgt.CDPSession = cdpDet
		if _, err := actSvc.Wait(ctx, dTgt, actions.WaitRequest{Ref: dRef}); !snapshot.IsStaleRef(err) {
			t.Fatalf("cdpWait(detached node error) = %v, want StaleRefError", err)
		}

		// 4c. Real headless Chromium DOM removal check (when Chrome is installed):
		// capture snapshot -> detach button via el.remove() WITHOUT re-snapshotting ->
		// Wait(Ref: btn.Ref) MUST verify live DOM attachment and return StaleRefError!
		if chromeBin, binErr := chrome.ResolveChromeBinary(""); binErr == nil {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				_, _ = io.WriteString(w, `<!doctype html><html><body><button id="gone">Remove Me</button></body></html>`)
			}))
			t.Cleanup(srv.Close)

			cCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()

			chromeMgr, err := chrome.NewManager(chrome.Config{
				HomeDir:    t.TempDir(),
				ComputerID: "comp-wait-dom-detach",
				ChromeBin:  chromeBin,
			})
			if err != nil {
				t.Fatalf("chrome.NewManager: %v", err)
			}
			t.Cleanup(func() { _ = chromeMgr.Close() })

			sessMgr, err := session.NewManager(session.Config{
				BoxDialer: session.BoxDialerFromBrowser(chromeMgr),
			})
			if err != nil {
				t.Fatalf("session.NewManager: %v", err)
			}
			t.Cleanup(func() { _ = sessMgr.Close() })

			cdpSess, err := sessMgr.Open(cCtx, session.OpenRequest{
				AccountID:  testAcctAcme,
				BotID:      "bot_wait_dom_detach",
				RunID:      "run-wait-dom-detach",
				ComputerID: "comp-wait-dom-detach",
				Headless:   true,
			})
			if err != nil {
				t.Fatalf("session.Manager.Open: %v", err)
			}
			t.Cleanup(func() { _ = cdpSess.Close() })
			liveTgt := actions.Target{
				AccountID:  testAcctAcme,
				BotID:      "bot_wait_dom_detach",
				RunID:      "run-wait-dom-detach",
				Origin:     "person",
				Mode:       ports.PolicyModeFull,
				BrowserID:  cdpSess.ID(),
				CDPSession: cdpSess,
			}
			if _, err := actSvc.Navigate(cCtx, liveTgt, actions.NavigateRequest{URL: srv.URL}); err != nil {
				t.Fatalf("real CDP Navigate: %v", err)
			}
			snap, err := actSvc.CaptureSnapshot(cCtx, liveTgt, snapshot.Options{})
			if err != nil {
				t.Fatalf("real CDP CaptureSnapshot: %v", err)
			}
			btn, ok := snap.FindByRoleAndName("button", "Remove Me")
			if !ok {
				t.Fatalf("real CDP snapshot missing Remove Me button")
			}

			// While attached, Wait(Ref: btn.Ref) MUST succeed!
			if _, err := actSvc.Wait(cCtx, liveTgt, actions.WaitRequest{Ref: btn.Ref, Timeout: 2 * time.Second}); err != nil {
				t.Fatalf("real CDP Wait(attached ref) = %v, want nil", err)
			}

			// Detach node directly from live DOM without re-snapshotting -> Wait MUST return StaleRefError!
			removed, err := session.RunAction(cCtx, cdpSess, chromedp.Evaluate[bool](`(() => { const el = document.getElementById('gone'); if (!el) return false; el.remove(); return true; })()`))
			if err != nil || !removed {
				t.Fatalf("detach button in DOM: removed=%v err=%v", removed, err)
			}
			if _, err := actSvc.Wait(cCtx, liveTgt, actions.WaitRequest{Ref: btn.Ref, Timeout: 2 * time.Second}); !snapshot.IsStaleRef(err) {
				t.Fatalf("real CDP Wait(detached DOM ref) = %v, want StaleRefError", err)
			}
		}
	})

	t.Run("5_PolicyDecisionMetricExactCountUnderTaintGuardUninstrumentedAndFakePolicy", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 17, 30, 0, 0, time.UTC))

		collectPolicyCount := func(t *testing.T, reader *sdkmetric.ManualReader) int64 {
			t.Helper()
			var rm metricdata.ResourceMetrics
			if err := reader.Collect(ctx, &rm); err != nil {
				t.Fatalf("Collect: %v", err)
			}
			var total int64
			for _, sm := range rm.ScopeMetrics {
				for _, m := range sm.Metrics {
					if m.Name != telemetry.MetricPolicyDecisions {
						continue
					}
					sum, ok := m.Data.(metricdata.Sum[int64])
					if !ok {
						t.Fatalf("unexpected metric data type %T", m.Data)
					}
					for _, dp := range sum.DataPoints {
						total += dp.Value
						if _, hasStep := dp.Attributes.Value("step"); !hasStep {
							t.Fatalf("hugo.policy.decisions missing 'step' attribute: %+v", dp.Attributes)
						}
					}
				}
			}
			return total
		}

		cases := []struct {
			name        string
			buildPolicy func(p *telemetry.Providers) ports.Policy
		}{
			{
				name: "TaintGuardWrappingInstrumentedEngine",
				buildPolicy: func(p *telemetry.Providers) ports.Policy {
					eng := polengine.New(polengine.WithTelemetry(p))
					return taint.NewGuard(eng, taint.New())
				},
			},
			{
				name: "UninstrumentedEngine",
				buildPolicy: func(_ *telemetry.Providers) ports.Policy {
					return polengine.New()
				},
			},
			{
				name: "TaintGuardWrappingUninstrumentedEngine",
				buildPolicy: func(_ *telemetry.Providers) ports.Policy {
					return taint.NewGuard(polengine.New(), taint.New())
				},
			},
			{
				name: "FakeAllowAllPolicy",
				buildPolicy: func(_ *telemetry.Providers) ports.Policy {
					return ports.AllowAllPolicy{}
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				reader := sdkmetric.NewManualReader()
				mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
				defer func() { _ = mp.Shutdown(context.Background()) }()
				inst, err := telemetry.NewInstruments(mp.Meter(telemetry.InstrumentationName))
				if err != nil {
					t.Fatalf("telemetry.NewInstruments: %v", err)
				}
				providers := &telemetry.Providers{MeterProvider: mp, Instruments: inst}

				sess := newCRMFixtureSession("sess-met-"+tc.name, ports.BrowserBackendPlaywrightMCP, "e3")
				svc := actions.NewService(actions.Config{
					Snapshots: snapshot.NewService(snapshot.Config{Clock: clk}),
					Policy:    tc.buildPolicy(providers),
					Audit:     actions.NewMemoryAuditRecorder(),
					Telemetry: providers,
					Clock:     clk,
				})
				tgt := actions.Target{
					AccountID:      testAcctAcme,
					BotID:          testBotAtlas,
					RunID:          "run-met-" + tc.name,
					Origin:         "person",
					Mode:           ports.PolicyModeFull,
					BrowserID:      sess.ID(),
					BrowserSession: sess,
				}
				if _, err := svc.Navigate(ctx, tgt, actions.NavigateRequest{URL: "https://hugo.localtest.me/fake/sites/crm"}); err != nil {
					t.Fatalf("Navigate: %v", err)
				}
				if got := collectPolicyCount(t, reader); got != 1 {
					t.Fatalf("%s: hugo.policy.decisions count = %d, want exact 1", tc.name, got)
				}
			})
		}
	})
}

// --- Round-3 incremental Bugbot regression tests (2 surgical items) ---

func TestBugbotRound3Fixes(t *testing.T) {
	t.Run("1_TaintGuardHardBlockEmitsPolicyDecisionMetricOnce", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 17, 50, 0, 0, time.UTC))

		reader := sdkmetric.NewManualReader()
		mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
		defer func() { _ = mp.Shutdown(context.Background()) }()
		inst, err := telemetry.NewInstruments(mp.Meter(telemetry.InstrumentationName))
		if err != nil {
			t.Fatalf("telemetry.NewInstruments: %v", err)
		}
		providers := &telemetry.Providers{MeterProvider: mp, Instruments: inst}

		tracker := taint.New()
		if _, err := tracker.RecordToolResult(ctx, taint.ToolObservation{
			AccountID: testAcctAcme,
			BotID:     testBotAtlas,
			RunID:     "run-taint-hb",
			ToolName:  "browser_snapshot",
			Source:    taint.SourceBrowser,
			Untrusted: true,
		}); err != nil {
			t.Fatalf("tracker.RecordToolResult: %v", err)
		}
		eng := polengine.New(polengine.WithTelemetry(providers))
		guard := taint.NewGuard(eng, tracker)

		sess := newCRMFixtureSession("sess-taint-hb", ports.BrowserBackendPlaywrightMCP, "e3")
		svc := actions.NewService(actions.Config{
			Snapshots:    snapshot.NewService(snapshot.Config{Clock: clk}),
			Policy:       guard,
			Audit:        actions.NewMemoryAuditRecorder(),
			TaintTracker: tracker,
			Telemetry:    providers,
			Clock:        clk,
		})
		tgt := actions.Target{
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			RunID:          "run-taint-hb",
			Origin:         "person",
			Mode:           ports.PolicyModeFull,
			BrowserID:      sess.ID(),
			BrowserSession: sess,
		}

		// Tainted Navigate to /api/v1/approvals/.../answer triggers taint.EvaluateTaintHardBlock
		// (RuleID: "taint_hard_block:approval_answer", Reason: taint.ReasonHardBlock, Step: taint.StepTaint)
		// BEFORE inner *policyengine.Engine.Decide runs.
		_, navErr := svc.Navigate(ctx, tgt, actions.NavigateRequest{
			URL: "https://hugo.localtest.me/api/v1/approvals/appr_1/answer",
		})
		if !errors.Is(navErr, actions.ErrPolicyDenied) {
			t.Fatalf("tainted Navigate(approvals answer) = %v, want ErrPolicyDenied", navErr)
		}

		collectPoints := func() (int64, bool, bool) {
			var rm metricdata.ResourceMetrics
			if err := reader.Collect(ctx, &rm); err != nil {
				t.Fatalf("Collect: %v", err)
			}
			var total int64
			var sawTaintStep, sawDenyOutcome bool
			for _, sm := range rm.ScopeMetrics {
				for _, m := range sm.Metrics {
					if m.Name != telemetry.MetricPolicyDecisions {
						continue
					}
					sum, ok := m.Data.(metricdata.Sum[int64])
					if !ok {
						t.Fatalf("unexpected metric data type %T", m.Data)
					}
					for _, dp := range sum.DataPoints {
						total += dp.Value
						if stepVal, ok := dp.Attributes.Value("step"); ok && stepVal.AsString() == taint.StepTaint {
							sawTaintStep = true
						}
						if outVal, ok := dp.Attributes.Value("outcome"); ok && outVal.AsString() == string(ports.PolicyOutcomeDeny) {
							sawDenyOutcome = true
						}
					}
				}
			}
			return total, sawTaintStep, sawDenyOutcome
		}

		total, sawTaintStep, sawDenyOutcome := collectPoints()
		if total != 1 || !sawTaintStep || !sawDenyOutcome {
			t.Fatalf("after taint hard-block: total=%d sawTaintStep=%v sawDenyOutcome=%v, want (1, true, true)", total, sawTaintStep, sawDenyOutcome)
		}

		// A normal Navigate through the same *taint.Guard delegates to inner instrumented
		// *policyengine.Engine and must increment total by exact +1 (no double-counting).
		if _, err := svc.Navigate(ctx, tgt, actions.NavigateRequest{URL: "https://hugo.localtest.me/fake/sites/crm"}); err != nil {
			t.Fatalf("allowed Navigate after taint hard-block: %v", err)
		}
		totalAfter, _, _ := collectPoints()
		if totalAfter != 2 {
			t.Fatalf("after allowed Navigate through *taint.Guard: total=%d, want exact 2", totalAfter)
		}
	})

	t.Run("2_AliasRebindingPurgesSelfKeyedAndPrevTargetStateAndRefs", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 17, 50, 0, 0, time.UTC))

		router := &recordingRouter{
			resolve: func(_ context.Context, _ ports.RouteRequest) (ports.RouteDecision, error) {
				return ports.RouteDecision{
					BackendKind: ports.BrowserBackendPlaywrightMCP,
					Tier:        ports.BrowserTierStateless,
					Mode:        ports.BrowserRoutingModeAuto,
				}, nil
			},
		}
		actSvc := actions.NewService(actions.Config{
			Snapshots: snapshot.NewService(snapshot.Config{Clock: clk}),
			Policy:    polengine.New(),
			Audit:     actions.NewMemoryAuditRecorder(),
			Router:    router,
			Clock:     clk,
		})

		// 2a. Self-keyed tid == sessSelf.ID() ("bot-self") switches to a replacement concrete session ("pw-replacement-2").
		sessSelf := newCRMFixtureSession("bot-self", ports.BrowserBackendPlaywrightMCP, "e3")
		sessSelf.currentURL = "https://old-self.acme.test/page"
		tgtSelf := actions.Target{
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			RunID:          "run-rebind-self",
			Origin:         "person",
			Mode:           ports.PolicyModeFull,
			BrowserID:      "bot-self",
			BrowserSession: sessSelf,
		}
		snapSelf, err := actSvc.CaptureSnapshot(ctx, tgtSelf, snapshot.Options{})
		if err != nil {
			t.Fatalf("CaptureSnapshot(self-keyed): %v", err)
		}
		expSelf, ok := snapSelf.FindByRoleAndName("button", "Export CSV")
		if !ok {
			t.Fatalf("missing Export CSV in self-keyed snapshot")
		}

		// Now switch logical "bot-self" to replacement concrete session "pw-replacement-2".
		sessReplacement := newCRMFixtureSession("pw-replacement-2", ports.BrowserBackendBrowserbaseMCP, "e9")
		sessReplacement.currentURL = "https://fresh-replacement.acme.test/home"
		tgtReplaced := tgtSelf
		tgtReplaced.BrowserSession = sessReplacement

		// Stale ref from self-keyed "bot-self" MUST NOT resolve on replacement session!
		if _, err := actSvc.Click(ctx, tgtReplaced, actions.ClickRequest{Ref: expSelf.Ref}); !snapshot.IsStaleRef(err) {
			t.Fatalf("Click(replacement session with self-keyed ref %q) = %v, want StaleRefError", expSelf.Ref, err)
		}
		if sessReplacement.clickCount.Load() != 0 {
			t.Fatalf("replacement session clicked stale self-keyed ref! clickCount=%d", sessReplacement.clickCount.Load())
		}
		if live := actSvc.Snapshots().Refs("bot-self").LiveCount(); live != 0 {
			t.Fatalf("self-keyed RefStore still has %d live refs after rebinding to replacement session", live)
		}
		// Router call for subsequent CaptureSnapshot on replacement session MUST NOT see old-self URL!
		router.mu.Lock()
		router.reqs = nil
		router.mu.Unlock()
		if _, err := actSvc.CaptureSnapshot(ctx, tgtReplaced, snapshot.Options{}); err != nil {
			t.Fatalf("CaptureSnapshot(replacement): %v", err)
		}
		router.mu.Lock()
		repReqs := slices.Clone(router.reqs)
		router.mu.Unlock()
		if len(repReqs) == 0 || repReqs[0].URL == "https://old-self.acme.test/page" {
			t.Fatalf("stale self-keyed URL leaked onto replacement session: %+v", repReqs)
		}

		// 2b. Concrete session cid ("pw-shared-1") moves from prevTID ("bot-prev") to new tid ("bot-next").
		sharedSess := newCRMFixtureSession("pw-shared-1", ports.BrowserBackendPlaywrightMCP, "e3")
		sharedSess.currentURL = "https://shared-crm.acme.test/leads"
		tgtPrev := actions.Target{
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			RunID:          "run-rebind-move",
			Origin:         "person",
			Mode:           ports.PolicyModeFull,
			BrowserID:      "bot-prev",
			BrowserSession: sharedSess,
		}
		snapPrev, err := actSvc.CaptureSnapshot(ctx, tgtPrev, snapshot.Options{})
		if err != nil {
			t.Fatalf("CaptureSnapshot(bot-prev): %v", err)
		}
		expPrev, ok := snapPrev.FindByRoleAndName("button", "Export CSV")
		if !ok {
			t.Fatalf("missing Export CSV in bot-prev snapshot")
		}
		// Also seed a ref directly under prevTID to confirm prevTID's own RefStore is purged on unbind.
		prevBatch := actSvc.Snapshots().Refs("bot-prev").BeginSnapshot()
		_ = prevBatch.Assign(snapshot.RefTarget{Role: "button", Name: "Legacy", BackendNodeID: 11})
		prevBatch.Commit()

		// Move concrete sharedSess from "bot-prev" to "bot-next".
		tgtNext := tgtPrev
		tgtNext.BrowserID = "bot-next"
		if _, err := actSvc.CaptureSnapshot(ctx, tgtNext, snapshot.Options{}); err != nil {
			t.Fatalf("CaptureSnapshot(bot-next): %v", err)
		}

		// prevTID ("bot-prev") MUST have zero live refs and zero stale cached URL!
		if live := actSvc.Snapshots().Refs("bot-prev").LiveCount(); live != 0 {
			t.Fatalf("unbound prevTID bot-prev still has %d live refs, want 0", live)
		}
		router.mu.Lock()
		router.reqs = nil
		router.mu.Unlock()
		freshPrevSess := newCRMFixtureSession("pw-fresh-prev", ports.BrowserBackendPlaywrightMCP, "e5")
		tgtPrevReused := tgtPrev
		tgtPrevReused.BrowserSession = freshPrevSess
		if _, err := actSvc.Click(ctx, tgtPrevReused, actions.ClickRequest{Ref: expPrev.Ref}); !snapshot.IsStaleRef(err) {
			t.Fatalf("Click(unbound bot-prev with old ref) = %v, want StaleRefError", err)
		}
		router.mu.Lock()
		prevReqs := slices.Clone(router.reqs)
		router.mu.Unlock()
		if len(prevReqs) == 0 || prevReqs[0].URL != "" {
			t.Fatalf("unbound prevTID bot-prev leaked stale URL into router request: %+v", prevReqs)
		}
	})
}

// --- Round-4 incremental Bugbot regression test (1-line alias guard) ---

func TestBugbotRound4Fix_AliasToSelfKeyedSessionPreservesCanonicalState(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 18, 10, 0, 0, time.UTC))

	sess := newCRMFixtureSession("pw-self-canonical-1", ports.BrowserBackendPlaywrightMCP, "btn-native-export")
	sess.nodes = []ports.BrowserNode{
		{Ref: "e1", Role: "textbox", Name: "Current Password", Sensitive: true},
		{Ref: "btn-native-export", Role: "button", Name: "Export CSV"},
	}

	router := &recordingRouter{
		resolve: func(_ context.Context, _ ports.RouteRequest) (ports.RouteDecision, error) {
			return ports.RouteDecision{
				BackendKind: ports.BrowserBackendPlaywrightMCP,
				Tier:        ports.BrowserTierStateless,
				Mode:        ports.BrowserRoutingModeAuto,
			}, nil
		},
	}
	polSpy := &spyPolicy{inner: polengine.New()}
	actSvc := actions.NewService(actions.Config{
		Snapshots: snapshot.NewService(snapshot.Config{Clock: clk}),
		Policy:    polSpy,
		Approvals: ports.AllowAllApprovals{},
		Audit:     actions.NewMemoryAuditRecorder(),
		Router:    router,
		Clock:     clk,
	})

	// Step 1: Navigate + CaptureSnapshot under self-keyed BrowserID == sess.ID().
	selfTgt := actions.Target{
		AccountID:      testAcctAcme,
		BotID:          testBotAtlas,
		RunID:          "run-r4-self-alias",
		Origin:         "person",
		Mode:           ports.PolicyModeFull,
		BrowserID:      sess.ID(),
		BrowserSession: sess,
	}
	if _, err := actSvc.Navigate(ctx, selfTgt, actions.NavigateRequest{URL: "https://self-keyed.acme.test/account"}); err != nil {
		t.Fatalf("self-keyed Navigate: %v", err)
	}
	if _, err := actSvc.CaptureSnapshot(ctx, selfTgt, snapshot.Options{}); err != nil {
		t.Fatalf("self-keyed CaptureSnapshot: %v", err)
	}

	// Step 2: Execute actions under a distinct logical Target.BrowserID != sess.ID()
	// bound to that SAME concrete session; currentURL, fieldNames, and nativeRefs
	// MUST all remain preserved and mirrored onto the logical alias!
	aliasTgt := selfTgt
	aliasTgt.BrowserID = "bot-logical-alias"

	// 2a. Native ref from the self-keyed snapshot MUST resolve via preserved nativeRefs!
	if _, err := actSvc.Click(ctx, aliasTgt, actions.ClickRequest{Ref: "btn-native-export"}); err != nil {
		t.Fatalf("alias Click(native ref btn-native-export) failed: %v", err)
	}
	if sess.exportRequested.Load() != 1 {
		t.Fatalf("expected Export CSV click via preserved nativeRef, exportRequested=%d", sess.exportRequested.Load())
	}

	// 2b. Page-level fieldNames ("Current Password") AND currentURL MUST remain preserved on Press!
	router.mu.Lock()
	router.reqs = nil
	router.mu.Unlock()
	if _, err := actSvc.Press(ctx, aliasTgt, actions.PressRequest{Key: "Enter"}); err != nil {
		t.Fatalf("alias Press(Enter): %v", err)
	}
	router.mu.Lock()
	pressRouteReqs := slices.Clone(router.reqs)
	router.mu.Unlock()
	if len(pressRouteReqs) == 0 || pressRouteReqs[0].URL != "https://self-keyed.acme.test/account" {
		t.Fatalf("alias Press router URL = %+v, want preserved %q", pressRouteReqs, "https://self-keyed.acme.test/account")
	}

	polReqs := polSpy.Requests()
	lastPol := polReqs[len(polReqs)-1]
	if lastPol.Kind != ports.ActionKindCredentialChange {
		t.Fatalf("alias Press ActionKind = %q, want %q (preserved page fieldNames)", lastPol.Kind, ports.ActionKindCredentialChange)
	}
	if lastPol.Metadata["page_url"] != "https://self-keyed.acme.test/account" || !strings.Contains(lastPol.Metadata["field_names"], "Current Password") {
		t.Fatalf("alias Press lost preserved state metadata: %+v", lastPol.Metadata)
	}
}

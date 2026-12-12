// Ticket: BRW-ACTIONS
package actions_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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
	lastTyped       string
	lastTypedSecret bool
	lastSelected    []string
	lastPressed     string
	lastUpload      ports.BrowserUploadRequest
	lastDownload    ports.BrowserDownloadRequest
	clickErr        error
	typeErr         error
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
	s.currentURL = rawURL
	if strings.Contains(rawURL, "/crm") {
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
	return nil
}

func (s *crmFixtureSession) Extract(_ context.Context, _ ports.BrowserExtractRequest) (ports.BrowserExtractResult, error) {
	return ports.BrowserExtractResult{Tainted: true}, nil
}

func (s *crmFixtureSession) Screenshot(_ context.Context, _ ports.BrowserScreenshotOpts) (ports.BrowserScreenshot, error) {
	return ports.BrowserScreenshot{MIMEType: "image/png", Tainted: true}, nil
}

func (s *crmFixtureSession) Wait(_ context.Context, _ ports.BrowserWaitOpts) error {
	s.mu.Lock()
	onDispatch := s.onDispatch
	s.mu.Unlock()
	if onDispatch != nil {
		onDispatch("wait")
	}
	return nil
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

func (s *crmFixtureSession) Close() error { return nil }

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
func (v *stubVault) ResolveForAction(_ context.Context, req ports.ResolveCredentialRequest) (ports.ResolvedCredential, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.requests = append(v.requests, req)
	cred, ok := v.credentials[req.CredentialName]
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

		// 2. Daemon-side `{secret: crm_password}` placeholder resolves from Vault AFTER policy & audit.
		res, err := actSvc.Type(ctx, tgt, actions.TypeRequest{
			Ref:  pwNode.Ref,
			Text: "{secret: crm_password}",
		})
		if err != nil {
			t.Fatalf("Type({secret: crm_password}): %v", err)
		}
		if !res.OK || crmSess.lastTyped != vaultSecret || !crmSess.lastTypedSecret {
			t.Fatalf("vault secret dispatch failed: ok=%v typedMatch=%v secretFlag=%v", res.OK, crmSess.lastTyped == vaultSecret, crmSess.lastTypedSecret)
		}

		// 3. Daemon-side `keychain:` secret_ref resolves from ports.Secrets AND scrubs errors if backend fails.
		crmSess.mu.Lock()
		crmSess.typeErr = fmt.Errorf("backend echoed %s during failure", keychainSecret)
		crmSess.mu.Unlock()
		_, err = actSvc.Type(ctx, tgt, actions.TypeRequest{
			Ref:       pwNode.Ref,
			SecretRef: "keychain:crm/api_pass",
		})
		if err == nil {
			t.Fatalf("expected scrubbed backend error")
		}
		if strings.Contains(err.Error(), keychainSecret) {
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

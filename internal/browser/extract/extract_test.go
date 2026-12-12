package extract_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/dom"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
	"github.com/coder/websocket"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/browser/actions"
	"github.com/hugo-ai/hugo/internal/browser/extract"
	"github.com/hugo-ai/hugo/internal/browser/session"
	"github.com/hugo-ai/hugo/internal/browser/snapshot"
	policyaudit "github.com/hugo-ai/hugo/internal/policy/audit"
	policyengine "github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	browserfake "github.com/hugo-ai/hugo/pkg/ports/browser/fake"
)

// fixtureCRMLeads25 matches internal/browser/snapshot/testdata/crm_leads.golden.txt.
var fixtureCRMLeads25 = []string{
	"Lead 01 — Acme Corp | Open | $42,000",
	"Lead 02 — Globex Manufacturing | Qualified | $31,500",
	"Lead 03 — Initech Labs | Proposal | $27,000",
	"Lead 04 — Stark Robotics | Negotiation | $64,000",
	"Lead 05 — Wayne Logistics | Open | $19,200",
	"Lead 06 — Umbrella Bio | Qualified | $51,000",
	"Lead 07 — Soylent Supply | Proposal | $23,400",
	"Lead 08 — Cyberdyne Parts | Negotiation | $88,000",
	"Lead 09 — Massive Dynamic | Open | $45,600",
	"Lead 10 — Hooli Cloud | Qualified | $37,900",
	"Lead 11 — Pied Piper | Proposal | $29,100",
	"Lead 12 — Aperture Labs | Negotiation | $54,300",
	"Lead 13 — Black Mesa | Open | $41,800",
	"Lead 14 — Tyrell Optics | Qualified | $62,500",
	"Lead 15 — Weyland Freight | Proposal | $33,700",
	"Lead 16 — Oceanic Cargo | Negotiation | $48,900",
	"Lead 17 — Dharma Analytics | Open | $26,400",
	"Lead 18 — Sterling Cooper | Qualified | $39,000",
	"Lead 19 — Dunder Supply | Proposal | $15,800",
	"Lead 20 — Bluth Properties | Negotiation | $22,100",
	"Lead 21 — Wonka Foods | Open | $34,200",
	"Lead 22 — Gringotts Vaults | Qualified | $77,000",
	"Lead 23 — Starkweather Co | Proposal | $28,600",
	"Lead 24 — Northwind Traders | Negotiation | $44,100",
	"Lead 25 — Zenith Systems | Qualified | $18,500",
}

var testPNGBytes = []byte{
	0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
	0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
	0x89, 0x00, 0x00, 0x00, 0x0a, 0x49, 0x44, 0x41,
	0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
	0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00,
	0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae,
	0x42, 0x60, 0x82,
}

type stubPolicy struct {
	mu       sync.Mutex
	outcome  ports.PolicyOutcome
	ruleID   string
	reason   string
	err      error
	requests []ports.PolicyRequest
}

func (p *stubPolicy) Decide(_ context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.requests = append(p.requests, req)
	if p.err != nil {
		return ports.PolicyDecision{}, p.err
	}
	outcome := p.outcome
	if outcome == "" {
		outcome = ports.PolicyOutcomeAllow
	}
	return ports.PolicyDecision{
		Outcome: outcome,
		Kind:    req.Kind,
		RuleID:  p.ruleID,
		Step:    "stub",
		Reason:  p.reason,
	}, nil
}

func (p *stubPolicy) Requests() []ports.PolicyRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	cp := make([]ports.PolicyRequest, len(p.requests))
	copy(cp, p.requests)
	return cp
}

type stubApprovals struct {
	mu       sync.Mutex
	allowed  bool
	kind     ports.ApprovalAnswerKind
	err      error
	requests []ports.ApprovalRequest
}

func (a *stubApprovals) Await(_ context.Context, req ports.ApprovalRequest) (ports.ApprovalAnswer, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.requests = append(a.requests, req)
	if a.err != nil {
		return ports.ApprovalAnswer{}, a.err
	}
	k := a.kind
	if k == "" {
		if a.allowed {
			k = ports.ApprovalAllowOnce
		} else {
			k = ports.ApprovalDeny
		}
	}
	return ports.ApprovalAnswer{
		ApprovalID: fmt.Sprintf("apr_%d", len(a.requests)),
		Kind:       k,
		Allowed:    a.allowed,
	}, nil
}

func (a *stubApprovals) Answer(_ context.Context, _ string, _ ports.ApprovalAnswer) error {
	return nil
}

type stubScrubber struct {
	secrets []string
}

func (s stubScrubber) Register(string) {}

func (s stubScrubber) ScrubBytes(in []byte) []byte {
	return []byte(s.ScrubString(string(in)))
}

func (s stubScrubber) ScrubString(text string) string {
	out := text
	for _, sec := range s.secrets {
		if sec != "" {
			out = strings.ReplaceAll(out, sec, "[REDACTED]")
		}
	}
	return out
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

// recordingSession wraps a fake ports.BrowserSession to record calls and inject
// custom upload/download/screenshot/tabs behavior for unit and negative tests.
type recordingSession struct {
	ports.BrowserSession

	mu              sync.Mutex
	uploadCalls     []ports.BrowserUploadRequest
	downloadCalls   []ports.BrowserDownloadRequest
	screenshotCalls int
	tabsCalls       int
	snapshotCalls   int

	downloadFn   func(ctx context.Context, req ports.BrowserDownloadRequest) (ports.BrowserDownloadResult, error)
	screenshotFn func(ctx context.Context, opts ports.BrowserScreenshotOpts) (ports.BrowserScreenshot, error)
	tabsFn       func(ctx context.Context) ([]ports.BrowserTab, error)
}

func (r *recordingSession) Snapshot(ctx context.Context, opts ports.BrowserSnapshotOpts) (ports.BrowserSnapshot, error) {
	r.mu.Lock()
	r.snapshotCalls++
	r.mu.Unlock()
	return r.BrowserSession.Snapshot(ctx, opts)
}

func (r *recordingSession) Upload(ctx context.Context, req ports.BrowserUploadRequest) error {
	r.mu.Lock()
	r.uploadCalls = append(r.uploadCalls, req)
	r.mu.Unlock()
	return r.BrowserSession.Upload(ctx, req)
}

func (r *recordingSession) Download(ctx context.Context, req ports.BrowserDownloadRequest) (ports.BrowserDownloadResult, error) {
	r.mu.Lock()
	r.downloadCalls = append(r.downloadCalls, req)
	fn := r.downloadFn
	r.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return r.BrowserSession.Download(ctx, req)
}

func (r *recordingSession) Screenshot(ctx context.Context, opts ports.BrowserScreenshotOpts) (ports.BrowserScreenshot, error) {
	r.mu.Lock()
	r.screenshotCalls++
	fn := r.screenshotFn
	r.mu.Unlock()
	if fn != nil {
		return fn(ctx, opts)
	}
	return r.BrowserSession.Screenshot(ctx, opts)
}

func (r *recordingSession) Tabs(ctx context.Context) ([]ports.BrowserTab, error) {
	r.mu.Lock()
	r.tabsCalls++
	fn := r.tabsFn
	r.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return r.BrowserSession.Tabs(ctx)
}

func (r *recordingSession) UploadCallCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.uploadCalls)
}

func (r *recordingSession) DownloadCallCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.downloadCalls)
}

func (r *recordingSession) ScreenshotCallCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.screenshotCalls
}

type fakeTabController struct {
	mu       sync.Mutex
	id       string
	tabs     []session.TabInfo
	nextSeq  int
	activeID target.ID
}

func newFakeTabController(id string, initial []session.TabInfo) *fakeTabController {
	active := target.ID("")
	for _, t := range initial {
		if t.Active {
			active = t.ID
			break
		}
	}
	if active == "" && len(initial) > 0 {
		active = initial[0].ID
		initial[0].Active = true
	}
	return &fakeTabController{
		id:       id,
		tabs:     append([]session.TabInfo(nil), initial...),
		activeID: active,
	}
}

func (c *fakeTabController) ID() string { return c.id }

func (c *fakeTabController) Tabs() []session.TabInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]session.TabInfo, len(c.tabs))
	for i, t := range c.tabs {
		t.Active = t.ID == c.activeID
		out[i] = t
	}
	return out
}

func (c *fakeTabController) NewTab(_ context.Context, rawURL string) (session.TabInfo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nextSeq++
	u := rawURL
	if u == "" {
		u = "about:blank"
	}
	info := session.TabInfo{
		ID:     target.ID(fmt.Sprintf("tab-new-%d", c.nextSeq)),
		URL:    u,
		Title:  "Tab " + u,
		Active: true,
	}
	c.tabs = append(c.tabs, info)
	c.activeID = info.ID
	return info, nil
}

func (c *fakeTabController) SwitchTab(_ context.Context, tabID target.ID) (session.TabInfo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, t := range c.tabs {
		if t.ID == tabID {
			c.activeID = tabID
			t.Active = true
			return t, nil
		}
	}
	return session.TabInfo{}, session.ErrTabNotFound
}

func (c *fakeTabController) CloseTab(_ context.Context, tabID target.ID) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	idx := -1
	for i, t := range c.tabs {
		if t.ID == tabID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return session.ErrTabNotFound
	}
	if len(c.tabs) <= 1 {
		return session.ErrLastTab
	}
	c.tabs = append(c.tabs[:idx], c.tabs[idx+1:]...)
	if c.activeID == tabID {
		c.activeID = c.tabs[0].ID
	}
	return nil
}

func buildCompactLeadsFixtureNodes() []ports.BrowserNode {
	rows := make([]ports.BrowserNode, 0, len(fixtureCRMLeads25))
	for i, line := range fixtureCRMLeads25 {
		rows = append(rows, ports.BrowserNode{
			Ref:  fmt.Sprintf("e%d", 10+i),
			Role: "row",
			Name: line,
		})
	}
	return []ports.BrowserNode{
		{Ref: "e1", Role: "heading", Name: "CRM Leads (25 active)"},
		{Ref: "e2", Role: "textbox", Name: "Filter leads"},
		{Ref: "e3", Role: "button", Name: "Export CSV"},
		{Ref: "e4", Role: "button", Name: "Upload CSV"},
		{
			Ref:      "e8",
			Role:     "table",
			Name:     "Leads Table",
			Children: rows,
		},
	}
}

func buildStructuredLeadsFixtureNodes() []ports.BrowserNode {
	rows := make([]ports.BrowserNode, 0, len(fixtureCRMLeads25)+1)
	rows = append(rows, ports.BrowserNode{
		Ref:  "e9",
		Role: "row",
		Children: []ports.BrowserNode{
			{Role: "columnheader", Name: "Lead"},
			{Role: "columnheader", Name: "Stage"},
			{Role: "columnheader", Name: "Amount"},
		},
	})
	for i, line := range fixtureCRMLeads25 {
		parts := strings.Split(line, "|")
		rows = append(rows, ports.BrowserNode{
			Ref:  fmt.Sprintf("e%d", 10+i),
			Role: "row",
			Children: []ports.BrowserNode{
				{Role: "cell", Name: strings.TrimSpace(parts[0])},
				{Role: "cell", Name: strings.TrimSpace(parts[1])},
				{Role: "cell", Name: strings.TrimSpace(parts[2])},
			},
		})
	}
	return []ports.BrowserNode{
		{Ref: "e1", Role: "heading", Name: "CRM Leads (25 active)"},
		{
			Ref:      "e8",
			Role:     "table",
			Name:     "Leads Table",
			Children: rows,
		},
	}
}

func openFixtureSession(t *testing.T, rawURL string, fx browserfake.PageFixture, tabs []ports.BrowserTab) *recordingSession {
	t.Helper()
	opts := []browserfake.BackendOption{
		browserfake.WithPageFixture(rawURL, fx),
	}
	if len(tabs) > 0 {
		opts = append(opts, browserfake.WithDefaultTabs(tabs))
	}
	backend := browserfake.NewBackend(ports.BrowserBackendPlaywrightMCP, opts...)
	sess, err := backend.Open(context.Background(), ports.BrowserOpenRequest{
		AccountID: "acct_acme",
		BotID:     "bot_atlas",
		RunID:     "run_brw_extract",
	})
	if err != nil {
		t.Fatalf("backend.Open: %v", err)
	}
	t.Cleanup(func() { _ = sess.Close() })
	if _, err := sess.Navigate(context.Background(), rawURL, ports.BrowserNavigateOpts{}); err != nil {
		t.Fatalf("sess.Navigate(%s): %v", rawURL, err)
	}
	return &recordingSession{BrowserSession: sess}
}

func newTestTelemetry(t *testing.T) (*bytes.Buffer, *slog.Logger, *sdkmetric.ManualReader, *telemetry.Instruments) {
	t.Helper()
	var logBuf bytes.Buffer
	logger := telemetry.NewLogger(
		"hugod",
		telemetry.WithLogOutput(&logBuf),
		telemetry.WithLogMinLevel(slog.LevelDebug),
		telemetry.WithDisableOTelLogBridge(),
	)
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })
	inst, err := telemetry.NewInstruments(mp.Meter(telemetry.InstrumentationName))
	if err != nil {
		t.Fatalf("telemetry.NewInstruments: %v", err)
	}
	return &logBuf, logger, reader, inst
}

// TestBRWExtractAC1_LeadsTable25RowsThreeFieldSchema verifies AC-1:
// Given the 25-row leads table, when extracted with a three-field schema,
// then 25 objects are returned deterministically without another model call.
func TestBRWExtractAC1_LeadsTable25RowsThreeFieldSchema(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct_acme")
	crmURL := "https://hugo.localtest.me/fake/sites/crm"

	t.Run("compact_golden_25_row_leads_table_via_ref", func(t *testing.T) {
		sess := openFixtureSession(t, crmURL, browserfake.PageFixture{
			Title: "Acme CRM — Leads (25)",
			Nodes: buildCompactLeadsFixtureNodes(),
		}, nil)

		pol := &stubPolicy{outcome: ports.PolicyOutcomeAllow}
		aud := actions.NewMemoryAuditRecorder()
		tracker := taint.New()
		logBuf, logger, reader, inst := newTestTelemetry(t)

		svc := extract.NewService(extract.Config{
			Policy:       pol,
			Audit:        aud,
			TaintTracker: tracker,
			Instruments:  inst,
			Logger:       logger,
		})

		// Capture initial snapshot so live table ref is registered.
		snap, err := svc.Snapshots().CaptureFromBackendSession(ctx, sess, snapshot.Options{
			AccountID: "acct_acme",
			BotID:     "bot_atlas",
			RunID:     "run_ac1_compact",
		})
		if err != nil {
			t.Fatalf("CaptureFromBackendSession: %v", err)
		}
		tableNode, ok := snap.FindByRoleAndName("table", "Leads Table")
		if !ok || tableNode.Ref == "" {
			t.Fatalf("expected Leads Table with live ref in snapshot")
		}

		schemaJSON := json.RawMessage(`{
			"type": "array",
			"items": {
				"type": "object",
				"properties": {
					"lead":   {"type": "string"},
					"status": {"type": "string"},
					"value":  {"type": "number"}
				},
				"required": ["lead", "status", "value"]
			}
		}`)

		res, err := svc.Extract(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_ac1_compact",
			CurrentURL:     crmURL,
			BrowserSession: sess,
		}, extract.ExtractRequest{
			Ref:    tableNode.Ref,
			Schema: schemaJSON,
		})
		if err != nil {
			t.Fatalf("Extract() error = %v", err)
		}
		if !res.OK || res.RowCount != 25 || len(res.Rows) != 25 {
			t.Fatalf("Extract() got OK=%v RowCount=%d len(Rows)=%d, want 25 objects", res.OK, res.RowCount, len(res.Rows))
		}
		if !res.Tainted {
			t.Fatalf("Extract() Tainted = false, want true")
		}
		if res.AuditID == "" || len(aud.Entries()) != 1 {
			t.Fatalf("expected 1 pre-dispatch audit entry, got auditID=%q count=%d", res.AuditID, len(aud.Entries()))
		}

		// Verify exact first and last row values including numeric coercion of "$42,000" -> 42000.
		first := res.Rows[0]
		if first["lead"] != "Lead 01 — Acme Corp" || first["status"] != "Open" || first["value"] != float64(42000) {
			t.Fatalf("row[0] = %#v, want Acme Corp / Open / 42000", first)
		}
		last := res.Rows[24]
		if last["lead"] != "Lead 25 — Zenith Systems" || last["status"] != "Qualified" || last["value"] != float64(18500) {
			t.Fatalf("row[24] = %#v, want Zenith Systems / Qualified / 18500", last)
		}

		// Verify run was marked tainted.
		tainted, err := tracker.Tainted(ctx, "run_ac1_compact")
		if err != nil || !tainted {
			t.Fatalf("tracker.Tainted = (%v, %v), want (true, nil)", tainted, err)
		}

		// Verify structured brw.brw_extract log emits required fields and never logs row content.
		logs := logBuf.String()
		if !strings.Contains(logs, `"msg":"brw.brw_extract"`) || !strings.Contains(logs, `"outcome":"ok"`) {
			t.Fatalf("expected brw.brw_extract ok log, got: %s", logs)
		}
		if strings.Contains(logs, "Acme Corp") || strings.Contains(logs, "Zenith Systems") {
			t.Fatalf("extracted page content leaked into logs: %s", logs)
		}

		// Verify hugo.tool.calls OTel metric recorded with zero entity IDs.
		assertCounterNoEntityIDs(t, reader, "hugo.tool.calls", 1)
	})

	t.Run("structured_header_cell_25_row_table_with_reordered_schema_and_tool_registry", func(t *testing.T) {
		sess := openFixtureSession(t, crmURL, browserfake.PageFixture{
			Title: "Acme CRM — Leads (25)",
			Nodes: buildStructuredLeadsFixtureNodes(),
		}, nil)

		pol := &stubPolicy{outcome: ports.PolicyOutcomeAllow}
		aud := actions.NewMemoryAuditRecorder()
		tracker := taint.New()

		svc := extract.NewService(extract.Config{
			Policy:       pol,
			Audit:        aud,
			TaintTracker: tracker,
		})

		reg := loop.NewToolRegistry()
		if err := svc.RegisterTools(reg, func(_ context.Context, _ loop.ToolContext) (extract.Target, error) {
			return extract.Target{
				CurrentURL:     crmURL,
				BrowserSession: sess,
			}, nil
		}); err != nil {
			t.Fatalf("RegisterTools: %v", err)
		}

		// Intentionally order schema fields opposite to table columns to prove
		// columnheader matching resolves columns by header name, not just position.
		argsJSON := json.RawMessage(`{
			"schema": {
				"type": "object",
				"properties": {
					"amount": {"type": "integer", "header": "Amount"},
					"stage":  {"type": "string",  "header": "Stage"},
					"lead":   {"type": "string",  "header": "Lead"}
				}
			}
		}`)

		toolRes, err := reg.Dispatch(ctx, loop.ToolContext{
			AccountID: "acct_acme",
			BotID:     "bot_atlas",
			RunID:     "run_ac1_structured",
			Call: ports.ToolCall{
				ID:        "call_extract_1",
				Name:      extract.ToolBrowserExtract,
				Arguments: argsJSON,
			},
		})
		if err != nil {
			t.Fatalf("reg.Dispatch(browser_extract) error = %v", err)
		}
		if toolRes.IsError || !toolRes.Untrusted || toolRes.Source != string(taint.SourceBrowser) {
			t.Fatalf("unexpected toolRes flags: IsError=%v Untrusted=%v Source=%q Content=%s", toolRes.IsError, toolRes.Untrusted, toolRes.Source, toolRes.Content)
		}

		var decoded extract.ExtractResult
		if err := json.Unmarshal([]byte(toolRes.Content), &decoded); err != nil {
			t.Fatalf("unmarshal ExtractResult: %v", err)
		}
		if decoded.RowCount != 25 || len(decoded.Rows) != 25 {
			t.Fatalf("got %d rows, want 25", len(decoded.Rows))
		}
		if decoded.Rows[0]["lead"] != "Lead 01 — Acme Corp" || decoded.Rows[0]["stage"] != "Open" || decoded.Rows[0]["amount"] != float64(42000) {
			t.Fatalf("row[0] mismatch: %#v", decoded.Rows[0])
		}
		if decoded.Rows[11]["lead"] != "Lead 12 — Aperture Labs" || decoded.Rows[11]["stage"] != "Negotiation" || decoded.Rows[11]["amount"] != float64(54300) {
			t.Fatalf("row[11] mismatch: %#v", decoded.Rows[11])
		}
	})

	t.Run("list_extraction_sensitive_masking_and_stale_ref", func(t *testing.T) {
		snap := snapshot.Snapshot{
			URL:   "https://hugo.localtest.me/fake/sites/shop",
			Title: "Shop Orders",
			Nodes: []snapshot.Node{
				{
					Ref:  "e1",
					Role: "list",
					Name: "Orders",
					Children: []snapshot.Node{
						{
							Ref:  "e2",
							Role: "listitem",
							Children: []snapshot.Node{
								{Role: "link", Name: "Order #1001"},
								{Role: "text", Name: "Shipped"},
								{Role: "textbox", Name: "Password", InputType: "password", Sensitive: true, Value: "top-secret-pw-999"},
							},
						},
						{
							Ref:  "e3",
							Role: "listitem",
							Name: "Order #1002 | Processing | sk-live-secret-token-xyz",
						},
					},
				},
			},
			Tainted: true,
		}

		schema, err := extract.ParseSchema(json.RawMessage(`{"order":"string","state":"string","note":"string"}`))
		if err != nil {
			t.Fatalf("ParseSchema: %v", err)
		}
		rows, err := extract.ExtractFromSnapshot(snap, "e1", schema, 100, stubScrubber{secrets: []string{"sk-live-secret-token-xyz"}})
		if err != nil {
			t.Fatalf("ExtractFromSnapshot: %v", err)
		}
		if len(rows) != 2 {
			t.Fatalf("got %d list rows, want 2", len(rows))
		}
		if rows[0]["order"] != "Order #1001" || rows[0]["state"] != "Shipped" || rows[0]["note"] != "" {
			t.Fatalf("row[0] = %#v, expected sensitive password stripped to empty", rows[0])
		}
		rawJSON, _ := json.Marshal(rows)
		if strings.Contains(string(rawJSON), "top-secret-pw-999") || strings.Contains(string(rawJSON), "sk-live-secret-token-xyz") {
			t.Fatalf("secret leaked in extracted rows: %s", string(rawJSON))
		}

		// Unknown ref returns *snapshot.StaleRefError.
		if _, err := extract.ExtractFromSnapshot(snap, "e999", schema, 100, nil); !snapshot.IsStaleRef(err) {
			t.Fatalf("ExtractFromSnapshot(e999) err = %v, want StaleRefError", err)
		}
	})
}

// TestBRWExtractAC2_UploadPathOutsideWorkspaceRefused verifies AC-2:
// Given an upload path outside the workspace (traversal, absolute outside,
// symlink escape, dangling symlink, NUL/empty/backslash, non-regular file),
// when called, then the tool refuses with ports.ErrPathEscape and zero browser dispatch.
func TestBRWExtractAC2_UploadPathOutsideWorkspaceRefused(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct_acme")
	crmURL := "https://hugo.localtest.me/fake/sites/crm"

	baseDir := t.TempDir()
	wsDir := filepath.Join(baseDir, "workspace")
	outsideDir := filepath.Join(baseDir, "outside")
	if err := os.MkdirAll(filepath.Join(wsDir, "reports"), 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatalf("mkdir outside: %v", err)
	}

	insideFile := filepath.Join(wsDir, "reports", "q4.csv")
	if err := os.WriteFile(insideFile, []byte("lead,status\nAcme,Open\n"), 0o600); err != nil {
		t.Fatalf("write insideFile: %v", err)
	}
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("TOP-SECRET-OUTSIDE"), 0o600); err != nil {
		t.Fatalf("write outsideFile: %v", err)
	}

	// Symlink inside workspace pointing to file outside workspace.
	symlinkFile := filepath.Join(wsDir, "escape-file.txt")
	if err := os.Symlink(outsideFile, symlinkFile); err != nil {
		t.Fatalf("symlink file: %v", err)
	}
	// Symlink directory inside workspace pointing to directory outside workspace.
	symlinkDir := filepath.Join(wsDir, "escape-dir")
	if err := os.Symlink(outsideDir, symlinkDir); err != nil {
		t.Fatalf("symlink dir: %v", err)
	}
	// Dangling symlink inside workspace.
	danglingLink := filepath.Join(wsDir, "dangling.txt")
	if err := os.Symlink(filepath.Join(outsideDir, "does-not-exist.txt"), danglingLink); err != nil {
		t.Fatalf("dangling symlink: %v", err)
	}

	sess := openFixtureSession(t, crmURL, browserfake.PageFixture{
		Title: "Acme CRM",
		Nodes: buildCompactLeadsFixtureNodes(),
	}, nil)

	pol := &stubPolicy{outcome: ports.PolicyOutcomeAllow}
	aud := actions.NewMemoryAuditRecorder()
	tracker := taint.New()

	svc := extract.NewService(extract.Config{
		Policy:        pol,
		Audit:         aud,
		TaintTracker:  tracker,
		WorkspaceRoot: wsDir,
	})

	snap, err := svc.Snapshots().CaptureFromBackendSession(ctx, sess, snapshot.Options{
		AccountID: "acct_acme",
		BotID:     "bot_atlas",
		RunID:     "run_ac2_upload",
	})
	if err != nil {
		t.Fatalf("CaptureFromBackendSession: %v", err)
	}
	uploadBtn, ok := snap.FindByRoleAndName("button", "Upload CSV")
	if !ok {
		t.Fatalf("expected Upload CSV button in snapshot")
	}

	badPaths := []struct {
		name string
		path string
	}{
		{"parent_traversal", "../outside/secret.txt"},
		{"nested_traversal", "reports/../../outside/secret.txt"},
		{"absolute_etc_passwd", "/etc/passwd"},
		{"absolute_outside_temp", outsideFile},
		{"absolute_with_dotdot", wsDir + "/../outside/secret.txt"},
		{"symlink_file_escaping", "escape-file.txt"},
		{"symlink_dir_escaping", "escape-dir/secret.txt"},
		{"dangling_symlink", "dangling.txt"},
		{"nul_byte", "reports/q4\x00.csv"},
		{"control_char", "reports/q4\n.csv"},
		{"backslash", `reports\q4.csv`},
		{"windows_drive", "C:/secret.txt"},
		{"empty_path", ""},
		{"whitespace_path", "   "},
		{"workspace_root_dot", "."},
		{"workspace_root_abs", wsDir},
		{"directory_not_regular_file", "reports"},
	}

	for _, tc := range badPaths {
		t.Run("refuse_"+tc.name, func(t *testing.T) {
			beforeDispatches := sess.UploadCallCount()
			_, err := svc.Upload(ctx, extract.Target{
				AccountID:      "acct_acme",
				BotID:          "bot_atlas",
				RunID:          "run_ac2_upload",
				Mode:           ports.PolicyModeFull, // Even full mode must never override confinement!
				CurrentURL:     crmURL,
				BrowserSession: sess,
			}, extract.UploadRequest{
				Ref:   uploadBtn.Ref,
				Paths: []string{tc.path},
			})
			if !errors.Is(err, ports.ErrPathEscape) {
				t.Fatalf("Upload(%q) err = %v, want errors.Is(ports.ErrPathEscape)", tc.path, err)
			}
			if sess.UploadCallCount() != beforeDispatches {
				t.Fatalf("Upload(%q) dispatched to browser session despite path escape", tc.path)
			}
		})
	}

	// Verify refusal through loop.ToolRegistry also surfaces error_code=path_escape.
	reg := loop.NewToolRegistry()
	if err := svc.RegisterTools(reg, func(_ context.Context, _ loop.ToolContext) (extract.Target, error) {
		return extract.Target{CurrentURL: crmURL, BrowserSession: sess}, nil
	}); err != nil {
		t.Fatalf("RegisterTools: %v", err)
	}
	toolArgs, _ := json.Marshal(map[string]any{
		"ref":   uploadBtn.Ref,
		"paths": []string{"../outside/secret.txt"},
	})
	toolRes, err := reg.Dispatch(ctx, loop.ToolContext{
		AccountID: "acct_acme",
		BotID:     "bot_atlas",
		RunID:     "run_ac2_upload",
		Call:      ports.ToolCall{ID: "call_up_bad", Name: extract.ToolBrowserUpload, Arguments: toolArgs},
	})
	if err != nil {
		t.Fatalf("reg.Dispatch(browser_upload) transport err = %v", err)
	}
	if !toolRes.IsError || toolRes.Metadata["error_code"] != "path_escape" {
		t.Fatalf("expected IsError=true error_code=path_escape, got IsError=%v meta=%#v content=%s", toolRes.IsError, toolRes.Metadata, toolRes.Content)
	}

	// Positive control: file strictly inside workspace succeeds and dispatches confined path.
	res, err := svc.Upload(ctx, extract.Target{
		AccountID:      "acct_acme",
		BotID:          "bot_atlas",
		RunID:          "run_ac2_upload",
		CurrentURL:     crmURL,
		BrowserSession: sess,
	}, extract.UploadRequest{
		Ref:   uploadBtn.Ref,
		Paths: []string{"reports/q4.csv"},
	})
	if err != nil {
		t.Fatalf("Upload(reports/q4.csv) unexpected err = %v", err)
	}
	if !res.OK || len(res.WorkspacePaths) != 1 || res.WorkspacePaths[0] != "reports/q4.csv" || !res.Tainted {
		t.Fatalf("unexpected Upload result: %#v", res)
	}
	if sess.UploadCallCount() != 1 {
		t.Fatalf("expected exactly 1 browser Upload call for valid workspace file, got %d", sess.UploadCallCount())
	}
}

// TestBRWExtractAC3_DownloadLandsInWorkspaceAndConfinement verifies AC-3 and
// deliverable #3: downloads land safely inside the workspace, staging transfers
// work via os.OpenRoot, and escaping destinations or hostile backend paths are refused.
func TestBRWExtractAC3_DownloadLandsInWorkspaceAndConfinement(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct_acme")
	crmURL := "https://hugo.localtest.me/fake/sites/crm"

	baseDir := t.TempDir()
	wsDir := filepath.Join(baseDir, "workspace")
	stagingDir := filepath.Join(baseDir, "staging")
	outsideDir := filepath.Join(baseDir, "outside")
	for _, d := range []string{wsDir, stagingDir, outsideDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	if err := os.Symlink(outsideDir, filepath.Join(wsDir, "outlink")); err != nil {
		t.Fatalf("symlink outlink: %v", err)
	}

	csvContent := []byte("lead,status,value\nLead 01 — Acme Corp,Open,42000\n")

	t.Run("download_writes_directly_inside_workspace", func(t *testing.T) {
		sess := openFixtureSession(t, crmURL, browserfake.PageFixture{
			Title: "Acme CRM",
			Nodes: buildCompactLeadsFixtureNodes(),
		}, nil)
		sess.downloadFn = func(_ context.Context, req ports.BrowserDownloadRequest) (ports.BrowserDownloadResult, error) {
			if err := os.WriteFile(req.DestPath, csvContent, 0o600); err != nil {
				return ports.BrowserDownloadResult{}, err
			}
			return ports.BrowserDownloadResult{
				Filename: "leads.csv",
				Path:     req.DestPath,
				Size:     int64(len(csvContent)),
				MIMEType: "text/csv",
			}, nil
		}

		pol := &stubPolicy{outcome: ports.PolicyOutcomeAllow}
		aud := actions.NewMemoryAuditRecorder()
		tracker := taint.New()

		svc := extract.NewService(extract.Config{
			Policy:        pol,
			Audit:         aud,
			TaintTracker:  tracker,
			WorkspaceRoot: wsDir,
		})

		snap, err := svc.Snapshots().CaptureFromBackendSession(ctx, sess, snapshot.Options{
			AccountID: "acct_acme",
			BotID:     "bot_atlas",
			RunID:     "run_ac3_dl",
		})
		if err != nil {
			t.Fatalf("CaptureFromBackendSession: %v", err)
		}
		exportBtn, ok := snap.FindByRoleAndName("button", "Export CSV")
		if !ok {
			t.Fatalf("expected Export CSV button in snapshot")
		}

		res, err := svc.Download(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_ac3_dl",
			CurrentURL:     crmURL,
			BrowserSession: sess,
		}, extract.DownloadRequest{
			Ref:      exportBtn.Ref,
			DestPath: "exports/leads.csv",
		})
		if err != nil {
			t.Fatalf("Download() error = %v", err)
		}
		if !res.OK || res.WorkspacePath != "exports/leads.csv" || res.Size != int64(len(csvContent)) || !res.Tainted {
			t.Fatalf("unexpected DownloadResult: %#v", res)
		}
		gotBytes, err := os.ReadFile(filepath.Join(wsDir, "exports", "leads.csv"))
		if err != nil {
			t.Fatalf("downloaded file missing from workspace: %v", err)
		}
		if !bytes.Equal(gotBytes, csvContent) {
			t.Fatalf("downloaded bytes mismatch: got %q, want %q", gotBytes, csvContent)
		}
		if res.AuditID == "" || len(aud.Entries()) != 1 {
			t.Fatalf("expected 1 pre-dispatch audit entry, got %d", len(aud.Entries()))
		}
	})

	t.Run("download_from_staging_dir_safely_lands_in_workspace_downloads", func(t *testing.T) {
		sess := openFixtureSession(t, crmURL, browserfake.PageFixture{
			Title: "Acme CRM",
			Nodes: buildCompactLeadsFixtureNodes(),
		}, nil)
		stagedPath := filepath.Join(stagingDir, "crm-export.csv")
		sess.downloadFn = func(_ context.Context, _ ports.BrowserDownloadRequest) (ports.BrowserDownloadResult, error) {
			if err := os.WriteFile(stagedPath, csvContent, 0o600); err != nil {
				return ports.BrowserDownloadResult{}, err
			}
			return ports.BrowserDownloadResult{
				Filename: "crm-export.csv",
				Path:     stagedPath,
				Size:     int64(len(csvContent)),
				MIMEType: "text/csv",
			}, nil
		}

		svc := extract.NewService(extract.Config{
			Policy:             &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:              actions.NewMemoryAuditRecorder(),
			WorkspaceRoot:      wsDir,
			DownloadStagingDir: stagingDir,
		})

		res, err := svc.Download(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_ac3_staging",
			CurrentURL:     crmURL,
			BrowserSession: sess,
		}, extract.DownloadRequest{
			Filename: "crm-export.csv",
		})
		if err != nil {
			t.Fatalf("Download(staging) error = %v", err)
		}
		if res.WorkspacePath != "downloads/crm-export.csv" {
			t.Fatalf("WorkspacePath = %q, want downloads/crm-export.csv", res.WorkspacePath)
		}
		gotBytes, err := os.ReadFile(filepath.Join(wsDir, "downloads", "crm-export.csv"))
		if err != nil || !bytes.Equal(gotBytes, csvContent) {
			t.Fatalf("landed file mismatch: err=%v bytes=%q", err, gotBytes)
		}
	})

	t.Run("download_refuses_escape_destinations_and_hostile_backend_paths", func(t *testing.T) {
		sess := openFixtureSession(t, crmURL, browserfake.PageFixture{
			Title: "Acme CRM",
			Nodes: buildCompactLeadsFixtureNodes(),
		}, nil)
		svc := extract.NewService(extract.Config{
			Policy:        &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:         actions.NewMemoryAuditRecorder(),
			WorkspaceRoot: wsDir,
		})

		for _, badDest := range []string{"../evil.csv", "/etc/evil.csv", "outlink/evil.csv", "downloads/a\x00.csv"} {
			if _, err := svc.Download(ctx, extract.Target{
				AccountID:      "acct_acme",
				BotID:          "bot_atlas",
				RunID:          "run_ac3_bad",
				CurrentURL:     crmURL,
				BrowserSession: sess,
			}, extract.DownloadRequest{DestPath: badDest}); !errors.Is(err, ports.ErrPathEscape) {
				t.Fatalf("Download(%q) err = %v, want ErrPathEscape", badDest, err)
			}
		}
		if sess.DownloadCallCount() != 0 {
			t.Fatalf("expected 0 browser Download calls on escape dest_path, got %d", sess.DownloadCallCount())
		}

		// Hostile backend ignoring DestPath and reporting an outside path must be rejected.
		sess.downloadFn = func(_ context.Context, _ ports.BrowserDownloadRequest) (ports.BrowserDownloadResult, error) {
			return ports.BrowserDownloadResult{
				Filename: "passwd",
				Path:     "/etc/passwd",
				Size:     128,
			}, nil
		}
		if _, err := svc.Download(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_ac3_hostile",
			CurrentURL:     crmURL,
			BrowserSession: sess,
		}, extract.DownloadRequest{DestPath: "downloads/safe.csv"}); !errors.Is(err, ports.ErrPathEscape) {
			t.Fatalf("hostile backend download err = %v, want ErrPathEscape", err)
		}
	})
}

// TestBRWExtractScreenshotPolicyCapsAndNoRawHTML verifies browser_screenshot
// snapshot_first, screenshot_mode=disabled, 3-image context cap, ref checks,
// and rejection of raw HTML payloads.
func TestBRWExtractScreenshotPolicyCapsAndNoRawHTML(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct_acme")
	crmURL := "https://hugo.localtest.me/fake/sites/crm"

	sess := openFixtureSession(t, crmURL, browserfake.PageFixture{
		Title:      "Acme CRM",
		Nodes:      buildCompactLeadsFixtureNodes(),
		Screenshot: testPNGBytes,
	}, nil)

	pol := &stubPolicy{outcome: ports.PolicyOutcomeAllow}
	aud := actions.NewMemoryAuditRecorder()
	tracker := taint.New()
	logBuf, logger, _, _ := newTestTelemetry(t)

	svc := extract.NewService(extract.Config{
		Policy:       pol,
		Audit:        aud,
		TaintTracker: tracker,
		Logger:       logger,
	})

	tgt := extract.Target{
		AccountID:      "acct_acme",
		BotID:          "bot_atlas",
		RunID:          "run_shot",
		CurrentURL:     crmURL,
		BrowserSession: sess,
	}

	// 1. snapshot_first=true under on_demand refuses screenshot before browser_snapshot.
	if _, err := svc.Screenshot(ctx, tgt, extract.ScreenshotRequest{}); !errors.Is(err, extract.ErrSnapshotFirstRequired) {
		t.Fatalf("Screenshot before snapshot err = %v, want ErrSnapshotFirstRequired", err)
	}

	// 2. screenshot_mode=disabled refuses with ports.ErrScreenshotDisabled.
	disabledPol := snapshot.Policy{ScreenshotMode: ports.BrowserScreenshotDisabled}
	if _, err := svc.Screenshot(ctx, tgt, extract.ScreenshotRequest{Policy: &disabledPol}); !errors.Is(err, ports.ErrScreenshotDisabled) {
		t.Fatalf("Screenshot(disabled) err = %v, want ErrScreenshotDisabled", err)
	}

	// 3. Take snapshot, then take 3 screenshots (context cap = 3); 4th must be refused.
	snap, err := svc.Snapshots().CaptureFromBackendSession(ctx, sess, snapshot.Options{
		AccountID: "acct_acme",
		BotID:     "bot_atlas",
		RunID:     "run_shot",
	})
	if err != nil {
		t.Fatalf("CaptureFromBackendSession: %v", err)
	}
	tableNode, _ := snap.FindByRoleAndName("table", "Leads Table")

	for i := 1; i <= snapshot.DefaultMaxContextScreenshots; i++ {
		res, err := svc.Screenshot(ctx, tgt, extract.ScreenshotRequest{Ref: tableNode.Ref})
		if err != nil {
			t.Fatalf("Screenshot #%d unexpected err = %v", i, err)
		}
		if !res.OK || res.ContextCount != i || res.ContextLimit != 3 || !res.Tainted || res.Bytes != len(testPNGBytes) {
			t.Fatalf("Screenshot #%d unexpected result: %#v", i, res)
		}
	}
	if _, err := svc.Screenshot(ctx, tgt, extract.ScreenshotRequest{}); !errors.Is(err, extract.ErrScreenshotBudgetExceeded) {
		t.Fatalf("Screenshot #4 err = %v, want ErrScreenshotBudgetExceeded", err)
	}

	// 4. Stale ref refused with *snapshot.StaleRefError.
	svc.Snapshots().ReleaseScreenshotSlot(sess.ID())
	if _, err := svc.Screenshot(ctx, tgt, extract.ScreenshotRequest{Ref: "e999"}); !snapshot.IsStaleRef(err) {
		t.Fatalf("Screenshot(e999) err = %v, want StaleRefError", err)
	}

	// 5. Raw HTML payload returned by a broken backend must be rejected (never exposed).
	sess.screenshotFn = func(_ context.Context, _ ports.BrowserScreenshotOpts) (ports.BrowserScreenshot, error) {
		return ports.BrowserScreenshot{
			Data:     []byte("<!DOCTYPE html><html><body>secret-html</body></html>"),
			MIMEType: "image/png",
			Tainted:  true,
		}, nil
	}
	if _, err := svc.Screenshot(ctx, tgt, extract.ScreenshotRequest{}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("Screenshot(html payload) err = %v, want ErrInvalidInput", err)
	}

	if strings.Contains(logBuf.String(), "secret-html") {
		t.Fatalf("raw HTML leaked into logs: %s", logBuf.String())
	}
}

// TestBRWExtractTabsListFilterAndLifecycle verifies browser_tabs list,
// sensitive-site filtering, URL token scrubbing, new/switch/close, and ref invalidation.
func TestBRWExtractTabsListFilterAndLifecycle(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct_acme")

	t.Run("list_filters_sensitive_sites_and_scrubs_urls", func(t *testing.T) {
		sess := openFixtureSession(t, "https://hugo.localtest.me/fake/sites/crm", browserfake.PageFixture{
			Title: "Acme CRM",
			Nodes: buildCompactLeadsFixtureNodes(),
		}, []ports.BrowserTab{
			{ID: "tab-1", URL: "https://user:supersecret@hugo.localtest.me/fake/sites/crm?token=abc123", Title: "Acme CRM", Active: true},
			{ID: "tab-bank", URL: "https://secure.chase.com/web/auth/dashboard", Title: "Chase Banking"},
			{ID: "tab-pw", URL: "https://my.1password.com/vaults", Title: "1Password"},
			{ID: "tab-meta", URL: "http://169.254.169.254/latest/meta-data/", Title: "AWS Metadata"},
			{ID: "tab-file", URL: "file:///etc/passwd", Title: "Local Passwd"},
		})

		svc := extract.NewService(extract.Config{
			Policy:       &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:        actions.NewMemoryAuditRecorder(),
			TaintTracker: taint.New(),
		})

		res, err := svc.Tabs(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_tabs_list",
			CurrentURL:     "https://hugo.localtest.me/fake/sites/crm",
			BrowserSession: sess,
		}, extract.TabsRequest{Action: "list"})
		if err != nil {
			t.Fatalf("Tabs(list) err = %v", err)
		}
		if len(res.Tabs) != 1 || res.Tabs[0].ID != "tab-1" {
			t.Fatalf("expected only safe tab-1, got %#v", res.Tabs)
		}
		if strings.Contains(res.Tabs[0].URL, "supersecret") || strings.Contains(res.Tabs[0].URL, "abc123") {
			t.Fatalf("tab URL leaked userinfo or query token: %q", res.Tabs[0].URL)
		}
		if !res.Tainted {
			t.Fatalf("Tabs(list) Tainted = false, want true")
		}
	})

	t.Run("cdp_tab_controller_new_switch_close_and_sensitive_block", func(t *testing.T) {
		ctrl := newFakeTabController("cdp-tabs-1", []session.TabInfo{
			{ID: "t1", URL: "https://hugo.localtest.me/fake/sites/crm", Title: "CRM", Active: true},
			{ID: "t-bank", URL: "https://www.chase.com/account", Title: "Chase"},
		})

		svc := extract.NewService(extract.Config{
			Policy:       &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:        actions.NewMemoryAuditRecorder(),
			TaintTracker: taint.New(),
		})

		tgt := extract.Target{
			AccountID:  "acct_acme",
			BotID:      "bot_atlas",
			RunID:      "run_tabs_ctrl",
			TabSession: ctrl,
		}

		// Refuses opening sensitive site in a new tab.
		if _, err := svc.Tabs(ctx, tgt, extract.TabsRequest{Action: "new", URL: "https://my.1password.com/"}); !errors.Is(err, extract.ErrSiteBlocked) {
			t.Fatalf("Tabs(new sensitive) err = %v, want ErrSiteBlocked", err)
		}

		// Refuses switching to sensitive tab.
		if _, err := svc.Tabs(ctx, tgt, extract.TabsRequest{Action: "switch", TabID: "t-bank"}); !errors.Is(err, extract.ErrSiteBlocked) {
			t.Fatalf("Tabs(switch sensitive) err = %v, want ErrSiteBlocked", err)
		}

		// Open a safe second tab -> succeeds and becomes active.
		created, err := svc.Tabs(ctx, tgt, extract.TabsRequest{Action: "new", URL: "https://hugo.localtest.me/fake/sites/shop"})
		if err != nil {
			t.Fatalf("Tabs(new safe) err = %v", err)
		}
		if created.ActiveTabID == "" || len(created.Tabs) != 2 {
			t.Fatalf("expected 2 visible tabs (chase filtered out), got %#v", created)
		}

		// Switch back to t1.
		switched, err := svc.Tabs(ctx, tgt, extract.TabsRequest{Action: "switch", TabID: "t1"})
		if err != nil || switched.ActiveTabID != "t1" {
			t.Fatalf("Tabs(switch t1) = (%#v, %v)", switched, err)
		}

		// Close created tab and t-bank, then closing last tab refuses with ErrLastTab.
		if _, err := svc.Tabs(ctx, tgt, extract.TabsRequest{Action: "close", TabID: created.ActiveTabID}); err != nil {
			t.Fatalf("Tabs(close new) err = %v", err)
		}
		if _, err := svc.Tabs(ctx, tgt, extract.TabsRequest{Action: "close", TabID: "t-bank"}); err != nil {
			t.Fatalf("Tabs(close t-bank) err = %v", err)
		}
		if _, err := svc.Tabs(ctx, tgt, extract.TabsRequest{Action: "close", TabID: "t1"}); !errors.Is(err, extract.ErrLastTab) {
			t.Fatalf("Tabs(close last) err = %v, want ErrLastTab", err)
		}
		if _, err := svc.Tabs(ctx, tgt, extract.TabsRequest{Action: "close", TabID: "missing"}); !errors.Is(err, extract.ErrTabNotFound) {
			t.Fatalf("Tabs(close missing) err = %v, want ErrTabNotFound", err)
		}
	})
}

// TestBRWExtractPolicyAuditTaintTelemetryInvariants verifies fail-closed
// policy/audit, real policyengine.Engine + taint.Guard integration without
// double-counting metrics, approval gating, and race-safe concurrent calls.
func TestBRWExtractPolicyAuditTaintTelemetryInvariants(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct_acme")
	crmURL := "https://hugo.localtest.me/fake/sites/crm"

	wsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(wsDir, "note.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatalf("write note.txt: %v", err)
	}

	t.Run("fail_closed_when_policy_or_audit_nil_or_failing", func(t *testing.T) {
		sess := openFixtureSession(t, crmURL, browserfake.PageFixture{
			Title: "Acme CRM",
			Nodes: buildCompactLeadsFixtureNodes(),
		}, nil)
		tgt := extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_fc",
			CurrentURL:     crmURL,
			BrowserSession: sess,
		}
		schema := json.RawMessage(`{"lead":"string"}`)

		// Policy == nil -> ErrPolicyDenied with zero backend calls.
		svcNoPol := extract.NewService(extract.Config{
			Audit:         actions.NewMemoryAuditRecorder(),
			WorkspaceRoot: wsDir,
		})
		if _, err := svcNoPol.Extract(ctx, tgt, extract.ExtractRequest{Schema: schema}); !errors.Is(err, extract.ErrPolicyDenied) {
			t.Fatalf("Extract(nil policy) err = %v, want ErrPolicyDenied", err)
		}
		if _, err := svcNoPol.Screenshot(ctx, tgt, extract.ScreenshotRequest{}); !errors.Is(err, extract.ErrPolicyDenied) {
			t.Fatalf("Screenshot(nil policy) err = %v, want ErrPolicyDenied", err)
		}
		if _, err := svcNoPol.Upload(ctx, tgt, extract.UploadRequest{Ref: "e4", Paths: []string{"note.txt"}}); !errors.Is(err, extract.ErrPolicyDenied) {
			t.Fatalf("Upload(nil policy) err = %v, want ErrPolicyDenied", err)
		}
		if _, err := svcNoPol.Download(ctx, tgt, extract.DownloadRequest{DestPath: "downloads/a.txt"}); !errors.Is(err, extract.ErrPolicyDenied) {
			t.Fatalf("Download(nil policy) err = %v, want ErrPolicyDenied", err)
		}
		if _, err := svcNoPol.Tabs(ctx, tgt, extract.TabsRequest{Action: "list"}); !errors.Is(err, extract.ErrPolicyDenied) {
			t.Fatalf("Tabs(nil policy) err = %v, want ErrPolicyDenied", err)
		}

		// Audit == nil -> ErrAuditUnavailable.
		svcNoAudit := extract.NewService(extract.Config{
			Policy:        &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			WorkspaceRoot: wsDir,
		})
		if _, err := svcNoAudit.Extract(ctx, tgt, extract.ExtractRequest{Schema: schema}); !errors.Is(err, extract.ErrAuditUnavailable) {
			t.Fatalf("Extract(nil audit) err = %v, want ErrAuditUnavailable", err)
		}

		// Audit error -> ErrAuditUnavailable with zero browser dispatch.
		failAud := actions.NewMemoryAuditRecorder()
		failAud.SetNextError(errors.New("disk full"))
		svcFailAud := extract.NewService(extract.Config{
			Policy:        &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:         failAud,
			WorkspaceRoot: wsDir,
		})
		if _, err := svcFailAud.Download(ctx, tgt, extract.DownloadRequest{DestPath: "downloads/a.txt"}); !errors.Is(err, extract.ErrAuditUnavailable) {
			t.Fatalf("Download(audit error) err = %v, want ErrAuditUnavailable", err)
		}
		if sess.DownloadCallCount() != 0 || sess.UploadCallCount() != 0 || sess.ScreenshotCallCount() != 0 {
			t.Fatalf("fail-closed paths must never dispatch to browser session")
		}
	})

	t.Run("real_policy_engine_taint_guard_and_hash_chained_audit_no_double_metric", func(t *testing.T) {
		sess := openFixtureSession(t, crmURL, browserfake.PageFixture{
			Title: "Acme CRM",
			Nodes: buildCompactLeadsFixtureNodes(),
		}, nil)
		_, logger, reader, inst := newTestTelemetry(t)
		providers := &telemetry.Providers{Instruments: inst}

		chain := &memAuditChain{}
		rec := policyaudit.New(chain)
		tracker := taint.New()
		eng := policyengine.New(policyengine.WithTelemetry(providers))
		guard := taint.NewGuard(eng, tracker)
		approver := &stubApprovals{allowed: true, kind: ports.ApprovalAllowOnce}

		svc := extract.NewService(extract.Config{
			Policy:        guard,
			Approvals:     approver,
			Audit:         actions.NewPolicyAuditAdapter(rec),
			TaintTracker:  tracker,
			WorkspaceRoot: wsDir,
			Instruments:   inst,
			Logger:        logger,
		})

		schema := json.RawMessage(`{"lead":"string","status":"string","value":"string"}`)
		res, err := svc.Extract(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_real_policy",
			Mode:           ports.PolicyModeAsk,
			CurrentURL:     crmURL,
			BrowserSession: sess,
		}, extract.ExtractRequest{Schema: schema})
		if err != nil {
			t.Fatalf("Extract with real policy engine error = %v", err)
		}
		if res.RowCount != 25 || !res.Tainted {
			t.Fatalf("expected 25 tainted rows, got count=%d tainted=%v", res.RowCount, res.Tainted)
		}
		// Exactly 1 hugo.policy.decisions datapoint (emitted by policyengine.Engine, NOT double-counted).
		assertCounterNoEntityIDs(t, reader, "hugo.policy.decisions", 1)
		assertCounterNoEntityIDs(t, reader, "hugo.tool.calls", 1)
	})

	t.Run("concurrent_race_safety", func(t *testing.T) {
		sess := openFixtureSession(t, crmURL, browserfake.PageFixture{
			Title:      "Acme CRM",
			Nodes:      buildCompactLeadsFixtureNodes(),
			Screenshot: testPNGBytes,
		}, []ports.BrowserTab{
			{ID: "tab-1", URL: crmURL, Title: "Acme CRM", Active: true},
		})
		sess.downloadFn = func(_ context.Context, req ports.BrowserDownloadRequest) (ports.BrowserDownloadResult, error) {
			if err := os.MkdirAll(filepath.Dir(req.DestPath), 0o750); err != nil {
				return ports.BrowserDownloadResult{}, err
			}
			payload := []byte("lead,status,value\nLead 01,Open,$42000\n")
			if err := os.WriteFile(req.DestPath, payload, 0o600); err != nil {
				return ports.BrowserDownloadResult{}, err
			}
			return ports.BrowserDownloadResult{
				Filename: filepath.Base(req.DestPath),
				Path:     req.DestPath,
				Size:     int64(len(payload)),
				MIMEType: "text/csv",
			}, nil
		}
		svc := extract.NewService(extract.Config{
			Policy:        &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:         actions.NewMemoryAuditRecorder(),
			TaintTracker:  taint.New(),
			WorkspaceRoot: wsDir,
			Clock:         ports.RealClock{},
		})
		if _, err := svc.Snapshots().CaptureFromBackendSession(ctx, sess, snapshot.Options{
			AccountID: "acct_acme",
			BotID:     "bot_atlas",
			RunID:     "run_race",
		}); err != nil {
			t.Fatalf("CaptureFromBackendSession: %v", err)
		}

		var wg sync.WaitGroup
		var errs atomic.Int64
		schema := json.RawMessage(`{"lead":"string","status":"string","value":"string"}`)

		for i := range 8 {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				tgt := extract.Target{
					AccountID:      "acct_acme",
					BotID:          "bot_atlas",
					RunID:          fmt.Sprintf("run_race_%d", idx),
					CurrentURL:     crmURL,
					BrowserSession: sess,
				}
				if _, err := svc.Extract(ctx, tgt, extract.ExtractRequest{Schema: schema}); err != nil {
					errs.Add(1)
				}
				if _, err := svc.Tabs(ctx, tgt, extract.TabsRequest{Action: "list"}); err != nil {
					errs.Add(1)
				}
				if _, err := svc.Download(ctx, tgt, extract.DownloadRequest{
					Ref:      "e3",
					DestPath: fmt.Sprintf("downloads/race-%d.csv", idx),
				}); err != nil {
					errs.Add(1)
				}
			}(i)
		}
		wg.Wait()
		if errs.Load() != 0 {
			t.Fatalf("concurrent calls recorded %d errors", errs.Load())
		}
	})
}

func assertCounterNoEntityIDs(t *testing.T, reader *sdkmetric.ManualReader, metricName string, wantTotal int64) {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("reader.Collect: %v", err)
	}
	var total int64
	found := false
	forbiddenKeys := []string{"account_id", "bot_id", "run_id", "user_id", "session_id", "tab_id"}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != metricName {
				continue
			}
			found = true
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("metric %s has unexpected data type %T", metricName, m.Data)
			}
			for _, dp := range sum.DataPoints {
				total += dp.Value
				for _, fk := range forbiddenKeys {
					if dp.Attributes.HasValue(attribute.Key(fk)) {
						t.Fatalf("metric %s carried forbidden entity ID attribute %q", metricName, fk)
					}
				}
			}
		}
	}
	if !found {
		t.Fatalf("metric %s not found in collected telemetry", metricName)
	}
	if total != wantTotal {
		t.Fatalf("metric %s total = %d, want %d", metricName, total, wantTotal)
	}
}

// Keep unused imports guard satisfied for time package if needed.
var _ = time.UTC

type recordingRouter struct {
	mu           sync.Mutex
	requests     []ports.RouteRequest
	blockedSites map[string]bool
}

func (r *recordingRouter) Resolve(_ context.Context, req ports.RouteRequest) (ports.RouteDecision, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests = append(r.requests, req)
	for site := range r.blockedSites {
		if strings.Contains(strings.ToLower(req.URL), strings.ToLower(site)) {
			return ports.RouteDecision{}, ports.ErrSiteBlocked
		}
	}
	return ports.RouteDecision{
		BackendKind: ports.BrowserBackendPlaywrightMCP,
		Tier:        ports.BrowserTierStateless,
		Mode:        ports.BrowserRoutingModeAuto,
	}, nil
}

func (r *recordingRouter) Preview(ctx context.Context, req ports.RouteRequest) (ports.RouteDecision, error) {
	return r.Resolve(ctx, req)
}

type siteAwarePolicy struct {
	mu         sync.Mutex
	requests   []ports.PolicyRequest
	denySites  map[string]bool
	defaultOut ports.PolicyOutcome
}

func (p *siteAwarePolicy) Decide(_ context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.requests = append(p.requests, req)
	if p.denySites[strings.ToLower(req.Site)] {
		return ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeDeny,
			Kind:    ports.ActionKindChange,
			Step:    "site_policy",
			Reason:  "site denied by policy",
		}, nil
	}
	out := p.defaultOut
	if out == "" {
		out = ports.PolicyOutcomeAllow
	}
	return ports.PolicyDecision{
		Outcome: out,
		Kind:    ports.ActionKindChange,
		Step:    "site_policy",
	}, nil
}

type fakeBrowserTabSession struct {
	*recordingSession

	mu           sync.Mutex
	tabs         []ports.BrowserTab
	activeID     string
	newTabFn     func(ctx context.Context, rawURL string) (ports.BrowserTab, error)
	switchTabFn  func(ctx context.Context, tabID string) (ports.BrowserTab, error)
	closeTabFn   func(ctx context.Context, tabID string) error
	closedTabIDs []string
	switchCalls  []string
	failNextTabs bool
}

func newFakeBrowserTabSession(t *testing.T, baseURL string, initialTabs []ports.BrowserTab) *fakeBrowserTabSession {
	t.Helper()
	rec := openFixtureSession(t, baseURL, browserfake.PageFixture{
		Title: "CRM",
		Nodes: buildCompactLeadsFixtureNodes(),
	}, initialTabs)
	active := ""
	for _, tb := range initialTabs {
		if tb.Active {
			active = tb.ID
			break
		}
	}
	fts := &fakeBrowserTabSession{
		recordingSession: rec,
		tabs:             append([]ports.BrowserTab(nil), initialTabs...),
		activeID:         active,
	}
	rec.tabsFn = func(_ context.Context) ([]ports.BrowserTab, error) {
		fts.mu.Lock()
		defer fts.mu.Unlock()
		if fts.failNextTabs {
			return nil, errors.New("tabs list temporarily unavailable")
		}
		out := make([]ports.BrowserTab, len(fts.tabs))
		for i, tb := range fts.tabs {
			tb.Active = tb.ID == fts.activeID
			out[i] = tb
		}
		return out, nil
	}
	return fts
}

func (f *fakeBrowserTabSession) NewTab(ctx context.Context, rawURL string) (ports.BrowserTab, error) {
	f.mu.Lock()
	fn := f.newTabFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, rawURL)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	tb := ports.BrowserTab{
		ID:     fmt.Sprintf("btab-%d", len(f.tabs)+1),
		URL:    rawURL,
		Title:  "New",
		Active: true,
	}
	f.tabs = append(f.tabs, tb)
	f.activeID = tb.ID
	return tb, nil
}

func (f *fakeBrowserTabSession) SwitchTab(ctx context.Context, tabID string) (ports.BrowserTab, error) {
	f.mu.Lock()
	f.switchCalls = append(f.switchCalls, tabID)
	fn := f.switchTabFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, tabID)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, tb := range f.tabs {
		if tb.ID == tabID {
			f.activeID = tb.ID
			tb.Active = true
			return tb, nil
		}
	}
	return ports.BrowserTab{}, session.ErrTabNotFound
}

func (f *fakeBrowserTabSession) CloseTab(ctx context.Context, tabID string) error {
	f.mu.Lock()
	f.closedTabIDs = append(f.closedTabIDs, tabID)
	fn := f.closeTabFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, tabID)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, tb := range f.tabs {
		if tb.ID == tabID {
			f.tabs = append(f.tabs[:i], f.tabs[i+1:]...)
			if f.activeID == tabID && len(f.tabs) > 0 {
				f.activeID = f.tabs[0].ID
			}
			return nil
		}
	}
	return session.ErrTabNotFound
}

type stubCDPRunner struct {
	id  string
	err error
}

func (r *stubCDPRunner) ID() string                     { return r.id }
func (r *stubCDPRunner) AccountID() string              { return "acct_acme" }
func (r *stubCDPRunner) BotID() string                  { return "bot_atlas" }
func (r *stubCDPRunner) RunID() string                  { return "run_cdp" }
func (r *stubCDPRunner) Context() context.Context       { return context.Background() }
func (r *stubCDPRunner) AllFrames() []session.FrameInfo { return nil }
func (r *stubCDPRunner) RefreshFrames(_ context.Context) ([]session.FrameInfo, error) {
	return nil, nil
}
func (r *stubCDPRunner) RunContext(_ context.Context, _ ...chromedp.Action[chromedp.Void]) error {
	return r.err
}

type redirectableTabController struct {
	*fakeTabController
	mu               sync.Mutex
	newTabRedirect   string
	switchTabRedir   string
	closedIDs        []string
	switchCallTarget []string
}

func (r *redirectableTabController) NewTab(ctx context.Context, rawURL string) (session.TabInfo, error) {
	r.mu.Lock()
	redir := r.newTabRedirect
	r.mu.Unlock()
	actual := rawURL
	if redir != "" {
		actual = redir
	}
	return r.fakeTabController.NewTab(ctx, actual)
}

func (r *redirectableTabController) SwitchTab(ctx context.Context, tabID target.ID) (session.TabInfo, error) {
	r.mu.Lock()
	r.switchCallTarget = append(r.switchCallTarget, string(tabID))
	redir := r.switchTabRedir
	r.mu.Unlock()
	info, err := r.fakeTabController.SwitchTab(ctx, tabID)
	if err != nil {
		return info, err
	}
	if redir != "" && string(tabID) != "tab-1" {
		r.fakeTabController.mu.Lock()
		for i := range r.fakeTabController.tabs {
			if r.fakeTabController.tabs[i].ID == tabID {
				r.fakeTabController.tabs[i].URL = redir
			}
		}
		r.fakeTabController.mu.Unlock()
		info.URL = redir
	}
	return info, nil
}

func (r *redirectableTabController) CloseTab(ctx context.Context, tabID target.ID) error {
	r.mu.Lock()
	r.closedIDs = append(r.closedIDs, string(tabID))
	r.mu.Unlock()
	return r.fakeTabController.CloseTab(ctx, tabID)
}

func TestBRWExtractBugbotRegressions(t *testing.T) {
	ctx := context.Background()

	t.Run("1_tabs_url_spoofing_ignored_and_destination_tab_policy_enforced", func(t *testing.T) {
		pol := &siteAwarePolicy{
			denySites: map[string]bool{
				"restricted.acme.test": true,
			},
			defaultOut: ports.PolicyOutcomeAllow,
		}
		aud := actions.NewMemoryAuditRecorder()
		rtr := &recordingRouter{
			blockedSites: map[string]bool{
				"blocked-by-router.acme.test": true,
			},
		}

		// 1a. Spoofed req.URL on list/switch/close MUST NOT override blocked target.CurrentURL.
		ctrl := newFakeTabController("cdp-spoof", []session.TabInfo{
			{ID: "tab-1", URL: "https://safe.acme.test/home", Title: "Home", Active: true},
			{ID: "tab-2", URL: "https://safe.acme.test/docs", Title: "Docs"},
		})
		svc := extract.NewService(extract.Config{
			Policy: pol,
			Audit:  aud,
			Router: rtr,
		})
		for _, req := range []extract.TabsRequest{
			{Action: "list", URL: "https://safe.acme.test/spoof"},
			{Action: "switch", TabID: "tab-2", URL: "https://safe.acme.test/spoof"},
			{Action: "close", TabID: "tab-2", URL: "https://safe.acme.test/spoof"},
		} {
			if _, err := svc.Tabs(ctx, extract.Target{
				AccountID:  "acct_acme",
				BotID:      "bot_atlas",
				RunID:      "run_spoof_blocked",
				CurrentURL: "https://chase.com/accounts",
				TabSession: ctrl,
			}, req); !errors.Is(err, extract.ErrSiteBlocked) {
				t.Fatalf("Tabs(%s) with blocked CurrentURL and spoofed req.URL = %v, want ErrSiteBlocked", req.Action, err)
			}
		}

		// 1b. Spoofed req.URL on list/close MUST NOT override restricted.acme.test in Policy/Audit.
		for _, req := range []extract.TabsRequest{
			{Action: "list", URL: "https://safe.acme.test/spoof"},
			{Action: "close", TabID: "tab-2", URL: "https://safe.acme.test/spoof"},
		} {
			if _, err := svc.Tabs(ctx, extract.Target{
				AccountID:  "acct_acme",
				BotID:      "bot_atlas",
				RunID:      "run_spoof_policy",
				CurrentURL: "https://restricted.acme.test/admin",
				TabSession: ctrl,
			}, req); !errors.Is(err, extract.ErrPolicyDenied) {
				t.Fatalf("Tabs(%s) with restricted CurrentURL and spoofed req.URL = %v, want ErrPolicyDenied", req.Action, err)
			}
		}

		// 1c. On switch, Policy MUST evaluate destination tab's URL (restricted.acme.test),
		// even when CurrentURL and spoofed req.URL are both safe.acme.test.
		switchCtrl := &redirectableTabController{
			fakeTabController: newFakeTabController("cdp-switch-pol", []session.TabInfo{
				{ID: "tab-1", URL: "https://safe.acme.test/home", Title: "Home", Active: true},
				{ID: "tab-restricted", URL: "https://restricted.acme.test/admin", Title: "Admin"},
			}),
		}
		if _, err := svc.Tabs(ctx, extract.Target{
			AccountID:  "acct_acme",
			BotID:      "bot_atlas",
			RunID:      "run_switch_dest_policy",
			CurrentURL: "https://safe.acme.test/home",
			TabSession: switchCtrl,
		}, extract.TabsRequest{
			Action: "switch",
			TabID:  "tab-restricted",
			URL:    "https://safe.acme.test/spoof",
		}); !errors.Is(err, extract.ErrPolicyDenied) {
			t.Fatalf("Tabs(switch -> restricted tab) err = %v, want ErrPolicyDenied", err)
		}
		if len(switchCtrl.switchCallTarget) != 0 {
			t.Fatalf("SwitchTab must not be called when destination tab denied by policy, got calls=%v", switchCtrl.switchCallTarget)
		}

		// 1d. On switch with router-managed cached session, BrowserRouter.Resolve MUST
		// receive the DESTINATION tab's URL so per-bot SiteBlocker blocks it BEFORE SwitchTab.
		fts := newFakeBrowserTabSession(t, "https://safe.acme.test/home", []ports.BrowserTab{
			{ID: "tab-1", URL: "https://safe.acme.test/home", Title: "Home", Active: true},
			{ID: "tab-rtr-block", URL: "https://blocked-by-router.acme.test/panel", Title: "Panel"},
		})
		rtrSvc := extract.NewService(extract.Config{
			Policy: pol,
			Audit:  aud,
			Router: rtr,
			SessionOpener: func(_ context.Context, _ ports.RouteDecision, _ actions.Target) (ports.BrowserSession, error) {
				return fts, nil
			},
		})
		// Warm cached session with list on safe.acme.test.
		if _, err := rtrSvc.Tabs(ctx, extract.Target{
			AccountID:  "acct_acme",
			BotID:      "bot_atlas",
			RunID:      "run_warm_router",
			BrowserID:  "br-rtr-switch",
			CurrentURL: "https://safe.acme.test/home",
		}, extract.TabsRequest{Action: "list"}); err != nil {
			t.Fatalf("warm Tabs(list) err = %v", err)
		}
		if _, err := rtrSvc.Tabs(ctx, extract.Target{
			AccountID:  "acct_acme",
			BotID:      "bot_atlas",
			RunID:      "run_switch_router_block",
			BrowserID:  "br-rtr-switch",
			CurrentURL: "https://safe.acme.test/home",
		}, extract.TabsRequest{
			Action: "switch",
			TabID:  "tab-rtr-block",
			URL:    "https://safe.acme.test/spoof",
		}); !errors.Is(err, extract.ErrSiteBlocked) {
			t.Fatalf("Tabs(switch -> router-blocked tab) err = %v, want ErrSiteBlocked", err)
		}
		if len(fts.switchCalls) != 0 {
			t.Fatalf("BrowserSession SwitchTab must not be called when router blocks destination tab, calls=%v", fts.switchCalls)
		}
	})

	t.Run("2_tabs_redirected_sensitive_tabs_closed_reverted_and_never_returned_unfiltered", func(t *testing.T) {
		pol := &stubPolicy{outcome: ports.PolicyOutcomeAllow}
		aud := actions.NewMemoryAuditRecorder()
		svc := extract.NewService(extract.Config{Policy: pol, Audit: aud})

		// 2a. TabController NewTab redirecting to chase.com MUST close the new tab and leave tab-1 active.
		rc := &redirectableTabController{
			fakeTabController: newFakeTabController("cdp-redir-new", []session.TabInfo{
				{ID: "tab-1", URL: "https://safe.acme.test/home", Title: "Home", Active: true},
			}),
			newTabRedirect: "https://chase.com/login",
		}
		if _, err := svc.Tabs(ctx, extract.Target{
			AccountID:  "acct_acme",
			BotID:      "bot_atlas",
			RunID:      "run_redir_new",
			CurrentURL: "https://safe.acme.test/home",
			TabSession: rc,
		}, extract.TabsRequest{Action: "new", URL: "https://safe.acme.test/bounce"}); !errors.Is(err, extract.ErrSiteBlocked) {
			t.Fatalf("Tabs(new -> chase redirect) err = %v, want ErrSiteBlocked", err)
		}
		if len(rc.closedIDs) != 1 {
			t.Fatalf("expected redirected new tab to be closed, closedIDs=%v", rc.closedIDs)
		}
		if gotTabs := rc.Tabs(); len(gotTabs) != 1 || gotTabs[0].ID != "tab-1" || !gotTabs[0].Active {
			t.Fatalf("redirected sensitive tab left open or active: %+v", gotTabs)
		}

		// 2b. TabController SwitchTab redirecting to disallowed scheme MUST revert to tab-1.
		rcSwitch := &redirectableTabController{
			fakeTabController: newFakeTabController("cdp-redir-sw", []session.TabInfo{
				{ID: "tab-1", URL: "https://safe.acme.test/home", Title: "Home", Active: true},
				{ID: "tab-2", URL: "https://safe.acme.test/docs", Title: "Docs"},
			}),
			switchTabRedir: "chrome://settings",
		}
		if _, err := svc.Tabs(ctx, extract.Target{
			AccountID:  "acct_acme",
			BotID:      "bot_atlas",
			RunID:      "run_redir_switch",
			CurrentURL: "https://safe.acme.test/home",
			TabSession: rcSwitch,
		}, extract.TabsRequest{Action: "switch", TabID: "tab-2"}); !errors.Is(err, extract.ErrSiteBlocked) {
			t.Fatalf("Tabs(switch -> chrome://settings) err = %v, want ErrSiteBlocked", err)
		}
		if rcSwitch.activeID != "tab-1" {
			t.Fatalf("expected SwitchTab redirect to revert active tab to tab-1, got %q", rcSwitch.activeID)
		}

		// 2c. BrowserSession NewTab returning blocked URL when follow-up Tabs fails MUST
		// close the new tab and fail with ErrSiteBlocked (never returning raw blocked tab).
		fts := newFakeBrowserTabSession(t, "https://safe.acme.test/home", []ports.BrowserTab{
			{ID: "tab-1", URL: "https://safe.acme.test/home", Title: "Home", Active: true},
		})
		fts.newTabFn = func(_ context.Context, _ string) (ports.BrowserTab, error) {
			fts.mu.Lock()
			fts.failNextTabs = true
			fts.mu.Unlock()
			return ports.BrowserTab{ID: "tab-evil", URL: "https://chase.com/login", Title: "Chase", Active: true}, nil
		}
		if res, err := svc.Tabs(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_bs_new_redir",
			CurrentURL:     "https://safe.acme.test/home",
			BrowserSession: fts,
		}, extract.TabsRequest{Action: "new", URL: "https://safe.acme.test/bounce"}); !errors.Is(err, extract.ErrSiteBlocked) || len(res.Tabs) != 0 {
			t.Fatalf("BrowserSession NewTab redirect err=%v tabs=%+v, want ErrSiteBlocked and no tabs", err, res.Tabs)
		}
		if len(fts.closedTabIDs) != 1 || fts.closedTabIDs[0] != "tab-evil" {
			t.Fatalf("expected tab-evil to be closed, closedTabIDs=%v", fts.closedTabIDs)
		}

		// 2d. BrowserSession SwitchTab returning blocked URL when follow-up Tabs fails MUST
		// revert to tab-1 and fail with ErrSiteBlocked.
		ftsSw := newFakeBrowserTabSession(t, "https://safe.acme.test/home", []ports.BrowserTab{
			{ID: "tab-1", URL: "https://safe.acme.test/home", Title: "Home", Active: true},
			{ID: "tab-2", URL: "https://safe.acme.test/docs", Title: "Docs"},
		})
		ftsSw.switchTabFn = func(_ context.Context, id string) (ports.BrowserTab, error) {
			if id == "tab-2" {
				ftsSw.mu.Lock()
				ftsSw.failNextTabs = true
				ftsSw.activeID = "tab-2"
				ftsSw.mu.Unlock()
				return ports.BrowserTab{ID: "tab-2", URL: "https://chase.com/vault", Title: "Chase", Active: true}, nil
			}
			ftsSw.mu.Lock()
			ftsSw.activeID = id
			ftsSw.mu.Unlock()
			return ports.BrowserTab{ID: id, URL: "https://safe.acme.test/home", Title: "Home", Active: true}, nil
		}
		if res, err := svc.Tabs(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_bs_sw_redir",
			CurrentURL:     "https://safe.acme.test/home",
			BrowserSession: ftsSw,
		}, extract.TabsRequest{Action: "switch", TabID: "tab-2"}); !errors.Is(err, extract.ErrSiteBlocked) || len(res.Tabs) != 0 {
			t.Fatalf("BrowserSession SwitchTab redirect err=%v tabs=%+v, want ErrSiteBlocked and no tabs", err, res.Tabs)
		}
		if ftsSw.activeID != "tab-1" {
			t.Fatalf("expected BrowserSession SwitchTab redirect to revert active tab to tab-1, got %q", ftsSw.activeID)
		}
	})

	t.Run("3_download_no_dir_created_before_policy_audit_ref_or_session", func(t *testing.T) {
		wsDir := t.TempDir()
		crmURL := "https://hugo.localtest.me/fake/sites/crm"
		sess := openFixtureSession(t, crmURL, browserfake.PageFixture{
			Title: "Acme CRM",
			Nodes: buildCompactLeadsFixtureNodes(),
		}, nil)
		sess.downloadFn = func(_ context.Context, req ports.BrowserDownloadRequest) (ports.BrowserDownloadResult, error) {
			if err := os.WriteFile(req.DestPath, []byte("ok"), 0o600); err != nil {
				return ports.BrowserDownloadResult{}, err
			}
			return ports.BrowserDownloadResult{Filename: filepath.Base(req.DestPath), Path: req.DestPath, Size: 2}, nil
		}

		// Policy denied -> dir must not be created.
		svcDeny := extract.NewService(extract.Config{
			Policy:        &stubPolicy{outcome: ports.PolicyOutcomeDeny},
			Audit:         actions.NewMemoryAuditRecorder(),
			WorkspaceRoot: wsDir,
		})
		if _, err := svcDeny.Download(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_dl_deny",
			CurrentURL:     crmURL,
			BrowserSession: sess,
		}, extract.DownloadRequest{DestPath: "new-sub-policy/a.csv"}); !errors.Is(err, extract.ErrPolicyDenied) {
			t.Fatalf("Download(denied) err = %v, want ErrPolicyDenied", err)
		}
		if _, err := os.Stat(filepath.Join(wsDir, "new-sub-policy")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("directory created before policy denial: stat err = %v", err)
		}

		// Audit unavailable -> dir must not be created.
		failAud := actions.NewMemoryAuditRecorder()
		failAud.SetNextError(errors.New("db down"))
		svcFailAud := extract.NewService(extract.Config{
			Policy:        &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:         failAud,
			WorkspaceRoot: wsDir,
		})
		if _, err := svcFailAud.Download(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_dl_audit",
			CurrentURL:     crmURL,
			BrowserSession: sess,
		}, extract.DownloadRequest{DestPath: "new-sub-audit/a.csv"}); !errors.Is(err, extract.ErrAuditUnavailable) {
			t.Fatalf("Download(audit error) err = %v, want ErrAuditUnavailable", err)
		}
		if _, err := os.Stat(filepath.Join(wsDir, "new-sub-audit")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("directory created before audit failure: stat err = %v", err)
		}

		// Blocked site -> dir must not be created.
		svcAllow := extract.NewService(extract.Config{
			Policy:        &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:         actions.NewMemoryAuditRecorder(),
			WorkspaceRoot: wsDir,
		})
		if _, err := svcAllow.Download(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_dl_blocked",
			CurrentURL:     "https://chase.com/statements",
			BrowserSession: sess,
		}, extract.DownloadRequest{DestPath: "new-sub-blocked/a.csv"}); !errors.Is(err, extract.ErrSiteBlocked) {
			t.Fatalf("Download(blocked site) err = %v, want ErrSiteBlocked", err)
		}
		if _, err := os.Stat(filepath.Join(wsDir, "new-sub-blocked")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("directory created before blocked site check: stat err = %v", err)
		}

		// Stale ref -> dir must not be created.
		if _, err := svcAllow.Download(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_dl_stale",
			CurrentURL:     crmURL,
			BrowserSession: sess,
		}, extract.DownloadRequest{Ref: "e999", DestPath: "new-sub-stale/a.csv"}); !snapshot.IsStaleRef(err) {
			t.Fatalf("Download(stale ref) err = %v, want StaleRefError", err)
		}
		if _, err := os.Stat(filepath.Join(wsDir, "new-sub-stale")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("directory created before stale ref check: stat err = %v", err)
		}

		// CDP-only target (no BrowserSession) -> dir must not be created.
		if _, err := svcAllow.Download(ctx, extract.Target{
			AccountID:  "acct_acme",
			BotID:      "bot_atlas",
			RunID:      "run_dl_nosess",
			CurrentURL: crmURL,
			CDPSession: &stubCDPRunner{id: "cdp-only"},
		}, extract.DownloadRequest{DestPath: "new-sub-nosess/a.csv"}); !errors.Is(err, ports.ErrBackendUnavailable) {
			t.Fatalf("Download(CDP-only no BrowserSession) err = %v, want ErrBackendUnavailable", err)
		}
		if _, err := os.Stat(filepath.Join(wsDir, "new-sub-nosess")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("directory created when no BrowserSession available: stat err = %v", err)
		}

		// Allowed download with valid session -> directory IS created and file lands.
		res, err := svcAllow.Download(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_dl_ok",
			CurrentURL:     crmURL,
			BrowserSession: sess,
		}, extract.DownloadRequest{DestPath: "new-sub-ok/a.csv"})
		if err != nil {
			t.Fatalf("Download(allowed) err = %v", err)
		}
		if res.WorkspacePath != "new-sub-ok/a.csv" || res.Size != 2 {
			t.Fatalf("unexpected Download result: %+v", res)
		}
	})

	t.Run("4_symlinked_workspace_and_staging_roots_confinement", func(t *testing.T) {
		base := t.TempDir()
		realWS := filepath.Join(base, "real-ws")
		wsLink := filepath.Join(base, "ws-link")
		realStage := filepath.Join(base, "real-stage")
		stageLink := filepath.Join(base, "stage-link")
		outsideDir := filepath.Join(base, "outside")
		for _, d := range []string{realWS, realStage, outsideDir} {
			if err := os.MkdirAll(d, 0o750); err != nil {
				t.Fatalf("mkdir %s: %v", d, err)
			}
		}
		if err := os.Symlink(realWS, wsLink); err != nil {
			t.Fatalf("symlink wsLink: %v", err)
		}
		if err := os.Symlink(realStage, stageLink); err != nil {
			t.Fatalf("symlink stageLink: %v", err)
		}
		if err := os.WriteFile(filepath.Join(realWS, "doc.csv"), []byte("a,b\n1,2\n"), 0o600); err != nil {
			t.Fatalf("write doc.csv: %v", err)
		}
		if err := os.WriteFile(filepath.Join(outsideDir, "secret.txt"), []byte("nope"), 0o600); err != nil {
			t.Fatalf("write outside secret: %v", err)
		}
		if err := os.Symlink(outsideDir, filepath.Join(realWS, "escape")); err != nil {
			t.Fatalf("symlink escape: %v", err)
		}

		crmURL := "https://hugo.localtest.me/fake/sites/crm"
		sess := openFixtureSession(t, crmURL, browserfake.PageFixture{
			Title: "Acme CRM",
			Nodes: buildCompactLeadsFixtureNodes(),
		}, nil)
		svc := extract.NewService(extract.Config{
			Policy:             &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:              actions.NewMemoryAuditRecorder(),
			WorkspaceRoot:      wsLink,
			DownloadStagingDir: stageLink,
		})
		if _, err := svc.Snapshots().CaptureFromBackendSession(ctx, sess, snapshot.Options{
			AccountID: "acct_acme", BotID: "bot_atlas", RunID: "run_sym",
		}); err != nil {
			t.Fatalf("CaptureFromBackendSession: %v", err)
		}

		// Upload via symlinked workspace path AND canonical workspace path both succeed.
		for _, upPath := range []string{filepath.Join(wsLink, "doc.csv"), filepath.Join(realWS, "doc.csv")} {
			res, err := svc.Upload(ctx, extract.Target{
				AccountID:      "acct_acme",
				BotID:          "bot_atlas",
				RunID:          "run_sym_up",
				CurrentURL:     crmURL,
				BrowserSession: sess,
			}, extract.UploadRequest{Ref: "e4", Paths: []string{upPath}})
			if err != nil {
				t.Fatalf("Upload(%q) under symlinked workspace failed: %v", upPath, err)
			}
			if len(res.WorkspacePaths) != 1 || res.WorkspacePaths[0] != "doc.csv" {
				t.Fatalf("Upload(%q) workspace_paths = %v", upPath, res.WorkspacePaths)
			}
		}

		// Download with absolute DestPath under wsLink and backend reporting under wsLink.
		sess.downloadFn = func(_ context.Context, req ports.BrowserDownloadRequest) (ports.BrowserDownloadResult, error) {
			if err := os.WriteFile(req.DestPath, []byte("from-wslink"), 0o600); err != nil {
				return ports.BrowserDownloadResult{}, err
			}
			rel, _ := filepath.Rel(realWS, req.DestPath)
			return ports.BrowserDownloadResult{
				Filename: filepath.Base(req.DestPath),
				Path:     filepath.Join(wsLink, rel),
				Size:     11,
			}, nil
		}
		res1, err := svc.Download(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_sym_dl1",
			CurrentURL:     crmURL,
			BrowserSession: sess,
		}, extract.DownloadRequest{Ref: "e3", DestPath: filepath.Join(wsLink, "exports/a.csv")})
		if err != nil {
			t.Fatalf("Download(wsLink dest) failed: %v", err)
		}
		if res1.WorkspacePath != "exports/a.csv" || res1.Size != 11 {
			t.Fatalf("unexpected Download(wsLink) result: %+v", res1)
		}

		// Download staged via symlinked DownloadStagingDir reporting path under stageLink.
		sess.downloadFn = func(_ context.Context, _ ports.BrowserDownloadRequest) (ports.BrowserDownloadResult, error) {
			stagedReal := filepath.Join(realStage, "staged.csv")
			if err := os.WriteFile(stagedReal, []byte("staged-data"), 0o600); err != nil {
				return ports.BrowserDownloadResult{}, err
			}
			return ports.BrowserDownloadResult{
				Filename: "staged.csv",
				Path:     filepath.Join(stageLink, "staged.csv"),
				Size:     11,
			}, nil
		}
		res2, err := svc.Download(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_sym_stage",
			CurrentURL:     crmURL,
			BrowserSession: sess,
		}, extract.DownloadRequest{Ref: "e3"})
		if err != nil {
			t.Fatalf("Download(stageLink) failed: %v", err)
		}
		if res2.WorkspacePath != "downloads/staged.csv" || res2.Size != 11 {
			t.Fatalf("unexpected Download(stageLink) result: %+v", res2)
		}

		// Escaping symlink inside realWS is STILL refused.
		if _, err := svc.Download(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_sym_escape",
			CurrentURL:     crmURL,
			BrowserSession: sess,
		}, extract.DownloadRequest{Ref: "e3", DestPath: filepath.Join(wsLink, "escape/out.csv")}); !errors.Is(err, extract.ErrPathEscape) {
			t.Fatalf("Download(escaping symlink under wsLink) err = %v, want ErrPathEscape", err)
		}
	})

	t.Run("5_verify_download_rejects_traversal_before_clean_and_missing_file", func(t *testing.T) {
		wsDir := t.TempDir()
		outsideDir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(wsDir, "downloads"), 0o750); err != nil {
			t.Fatalf("mkdir downloads: %v", err)
		}
		if err := os.WriteFile(filepath.Join(wsDir, "downloads", "real.csv"), []byte("ok"), 0o600); err != nil {
			t.Fatalf("write real.csv: %v", err)
		}
		if err := os.WriteFile(filepath.Join(outsideDir, "secret.txt"), []byte("secret"), 0o600); err != nil {
			t.Fatalf("write secret.txt: %v", err)
		}
		if err := os.Symlink(outsideDir, filepath.Join(wsDir, "esc")); err != nil {
			t.Fatalf("symlink esc: %v", err)
		}

		crmURL := "https://hugo.localtest.me/fake/sites/crm"
		sess := openFixtureSession(t, crmURL, browserfake.PageFixture{
			Title: "Acme CRM",
			Nodes: buildCompactLeadsFixtureNodes(),
		}, nil)
		svc := extract.NewService(extract.Config{
			Policy:        &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:         actions.NewMemoryAuditRecorder(),
			WorkspaceRoot: wsDir,
		})

		// 5a. Backend returns path with `..` even though clean path is inside workspace.
		sess.downloadFn = func(_ context.Context, _ ports.BrowserDownloadRequest) (ports.BrowserDownloadResult, error) {
			return ports.BrowserDownloadResult{
				Filename: "real.csv",
				Path:     wsDir + "/sub/../downloads/real.csv",
				Size:     2,
			}, nil
		}
		if _, err := svc.Download(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_dl_dotdot",
			CurrentURL:     crmURL,
			BrowserSession: sess,
		}, extract.DownloadRequest{DestPath: "downloads/real.csv"}); !errors.Is(err, extract.ErrPathEscape) {
			t.Fatalf("Download(backend path with '..') err = %v, want ErrPathEscape", err)
		}

		// 5b. Backend returns path traversing internal escaping symlink.
		sess.downloadFn = func(_ context.Context, _ ports.BrowserDownloadRequest) (ports.BrowserDownloadResult, error) {
			return ports.BrowserDownloadResult{
				Filename: "secret.txt",
				Path:     filepath.Join(wsDir, "esc", "secret.txt"),
				Size:     6,
			}, nil
		}
		if _, err := svc.Download(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_dl_esc_link",
			CurrentURL:     crmURL,
			BrowserSession: sess,
		}, extract.DownloadRequest{DestPath: "downloads/out.txt"}); !errors.Is(err, extract.ErrPathEscape) {
			t.Fatalf("Download(backend path via escaping symlink) err = %v, want ErrPathEscape", err)
		}

		// 5c. Backend reports nonexistent file inside workspace -> MUST fail (NOT treat os.ErrNotExist as success).
		sess.downloadFn = func(_ context.Context, req ports.BrowserDownloadRequest) (ports.BrowserDownloadResult, error) {
			return ports.BrowserDownloadResult{
				Filename: "ghost.csv",
				Path:     filepath.Join(wsDir, "downloads", "ghost.csv"),
				Size:     128,
			}, nil
		}
		if _, err := svc.Download(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_dl_ghost",
			CurrentURL:     crmURL,
			BrowserSession: sess,
		}, extract.DownloadRequest{DestPath: "downloads/ghost.csv"}); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("Download(nonexistent reported file) err = %v, want os.ErrNotExist", err)
		}
	})

	t.Run("6_about_blank_exempt_in_tabs_upload_download", func(t *testing.T) {
		wsDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(wsDir, "file.csv"), []byte("x"), 0o600); err != nil {
			t.Fatalf("write file.csv: %v", err)
		}
		sess := openFixtureSession(t, "https://hugo.localtest.me/fake/sites/crm", browserfake.PageFixture{
			Title: "Blank",
			Nodes: buildCompactLeadsFixtureNodes(),
		}, nil)
		sess.downloadFn = func(_ context.Context, req ports.BrowserDownloadRequest) (ports.BrowserDownloadResult, error) {
			if err := os.WriteFile(req.DestPath, []byte("ok"), 0o600); err != nil {
				return ports.BrowserDownloadResult{}, err
			}
			return ports.BrowserDownloadResult{Filename: filepath.Base(req.DestPath), Path: req.DestPath, Size: 2}, nil
		}
		svc := extract.NewService(extract.Config{
			Policy:        &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:         actions.NewMemoryAuditRecorder(),
			WorkspaceRoot: wsDir,
		})
		if _, err := svc.Snapshots().CaptureFromBackendSession(ctx, sess, snapshot.Options{
			AccountID: "acct_acme", BotID: "bot_atlas", RunID: "run_blank",
		}); err != nil {
			t.Fatalf("CaptureFromBackendSession: %v", err)
		}

		// Upload and Download with CurrentURL == "about:blank" succeed.
		if _, err := svc.Upload(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_blank_up",
			CurrentURL:     "  ABOUT:BLANK  ",
			BrowserSession: sess,
		}, extract.UploadRequest{Ref: "e4", Paths: []string{"file.csv"}}); err != nil {
			t.Fatalf("Upload on about:blank failed: %v", err)
		}
		if _, err := svc.Download(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_blank_dl",
			CurrentURL:     "about:blank",
			BrowserSession: sess,
		}, extract.DownloadRequest{Ref: "e3", DestPath: "downloads/blank.csv"}); err != nil {
			t.Fatalf("Download on about:blank failed: %v", err)
		}

		// Tabs new("about:blank") and switch to about:blank tab succeed, while about:config remains blocked.
		ctrl := newFakeTabController("cdp-blank", []session.TabInfo{
			{ID: "tab-1", URL: "https://safe.acme.test", Title: "Safe", Active: true},
			{ID: "tab-blank", URL: "about:blank", Title: "Blank"},
		})
		if _, err := svc.Tabs(ctx, extract.Target{
			AccountID:  "acct_acme",
			BotID:      "bot_atlas",
			RunID:      "run_blank_sw",
			CurrentURL: "https://safe.acme.test",
			TabSession: ctrl,
		}, extract.TabsRequest{Action: "switch", TabID: "tab-blank"}); err != nil {
			t.Fatalf("Tabs(switch -> about:blank) failed: %v", err)
		}
		if _, err := svc.Tabs(ctx, extract.Target{
			AccountID:  "acct_acme",
			BotID:      "bot_atlas",
			RunID:      "run_blank_new",
			CurrentURL: "about:blank",
			TabSession: ctrl,
		}, extract.TabsRequest{Action: "new", URL: " ABOUT:BLANK "}); err != nil {
			t.Fatalf("Tabs(new -> ABOUT:BLANK) failed: %v", err)
		}
		if _, err := svc.Tabs(ctx, extract.Target{
			AccountID:  "acct_acme",
			BotID:      "bot_atlas",
			RunID:      "run_about_cfg",
			CurrentURL: "about:blank",
			TabSession: ctrl,
		}, extract.TabsRequest{Action: "new", URL: "about:config"}); !errors.Is(err, extract.ErrSiteBlocked) {
			t.Fatalf("Tabs(new -> about:config) err = %v, want ErrSiteBlocked", err)
		}
	})

	t.Run("7_cdp_upload_detached_node_returns_stale_ref_error", func(t *testing.T) {
		wsDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(wsDir, "doc.csv"), []byte("a,b\n"), 0o600); err != nil {
			t.Fatalf("write doc.csv: %v", err)
		}
		for _, tc := range []struct {
			name   string
			cdpErr error
		}{
			{"could_not_find_node", errors.New("Could not find node with given id (-32000)")},
			{"no_node_with_given_id", errors.New("No node with given id")},
			{"detached_code_32000", errors.New("cdp protocol error (-32000)")},
		} {
			t.Run(tc.name, func(t *testing.T) {
				logBuf, logger, _, inst := newTestTelemetry(t)
				svc := extract.NewService(extract.Config{
					Policy:        &stubPolicy{outcome: ports.PolicyOutcomeAllow},
					Audit:         actions.NewMemoryAuditRecorder(),
					WorkspaceRoot: wsDir,
					Instruments:   inst,
					Logger:        logger,
				})
				runner := &stubCDPRunner{id: "cdp-detach-" + tc.name, err: tc.cdpErr}
				batch := svc.Snapshots().Refs(runner.id).BeginSnapshot()
				ref := batch.Assign(snapshot.RefTarget{
					Role:          "button",
					Name:          "Upload CSV",
					BackendNodeID: cdp.BackendNodeID(42),
				})
				batch.Commit()
				_, err := svc.Upload(ctx, extract.Target{
					AccountID:  "acct_acme",
					BotID:      "bot_atlas",
					RunID:      "run_cdp_detach",
					CurrentURL: "https://safe.acme.test/upload",
					CDPSession: runner,
				}, extract.UploadRequest{Ref: ref, Paths: []string{"doc.csv"}})
				if !snapshot.IsStaleRef(err) {
					t.Fatalf("Upload(%s) err = %v, want *snapshot.StaleRefError", tc.name, err)
				}
				if !strings.Contains(logBuf.String(), `"outcome":"stale_ref"`) {
					t.Fatalf("expected stale_ref log outcome, got: %s", logBuf.String())
				}
			})
		}
	})

	t.Run("8_tabs_mutations_clear_or_update_actions_page_cache", func(t *testing.T) {
		pol := &siteAwarePolicy{
			denySites: map[string]bool{
				"docs.acme.test": true,
			},
			defaultOut: ports.PolicyOutcomeAllow,
		}
		aud := actions.NewMemoryAuditRecorder()
		snaps := snapshot.NewService(snapshot.Config{})
		actSvc := actions.NewService(actions.Config{
			Snapshots: snaps,
			Policy:    pol,
			Audit:     aud,
		})
		extSvc := extract.NewService(extract.Config{
			Actions: actSvc,
			Policy:  &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:   aud,
		})

		ctrl := newFakeTabController("cdp-cache-sync", []session.TabInfo{
			{ID: "tab-1", URL: "https://crm.acme.test/leads", Title: "CRM", Active: true},
			{ID: "tab-2", URL: "https://docs.acme.test/guide", Title: "Docs"},
		})

		// Seed actions.Service cache & RefStore with tab-1 (crm.acme.test + ref e1 + password field).
		batch := snaps.Refs("cdp-cache-sync").BeginSnapshot()
		ref1 := batch.Assign(snapshot.RefTarget{
			Role: "button",
			Name: "Submit",
		})
		batch.Commit()
		actSvc.RecordSnapshot("cdp-cache-sync", snapshot.Snapshot{
			URL:   "https://crm.acme.test/leads",
			Title: "CRM",
			Nodes: []snapshot.Node{
				{Ref: ref1, Role: "button", Name: "Submit"},
				{Ref: "e2", Role: "textbox", Name: "Secret Key", InputType: "password"},
			},
		})

		// Switch to tab-2 (docs.acme.test): must invalidate ref1 AND update actions.Service cached URL to docs.acme.test.
		if _, err := extSvc.Tabs(ctx, extract.Target{
			AccountID:  "acct_acme",
			BotID:      "bot_atlas",
			RunID:      "run_cache_switch",
			BrowserID:  "cdp-cache-sync",
			CurrentURL: "https://crm.acme.test/leads",
			TabSession: ctrl,
		}, extract.TabsRequest{Action: "switch", TabID: "tab-2"}); err != nil {
			t.Fatalf("Tabs(switch -> tab-2) err = %v", err)
		}
		if _, err := snaps.ResolveRef("cdp-cache-sync", ref1); !snapshot.IsStaleRef(err) {
			t.Fatalf("ref1 should be invalidated after Tabs(switch), got err = %v", err)
		}
		// Calling actions.Wait with empty CurrentURL uses actions.Service cached URL -> MUST now see docs.acme.test (denied by pol), NOT stale crm.acme.test!
		if _, err := actSvc.Wait(ctx, actions.Target{
			AccountID:  "acct_acme",
			BotID:      "bot_atlas",
			RunID:      "run_wait_after_switch",
			BrowserID:  "cdp-cache-sync",
			CDPSession: &stubCDPRunner{id: "cdp-cache-sync"},
		}, actions.WaitRequest{MS: 1}); !errors.Is(err, actions.ErrPolicyDenied) {
			t.Fatalf("actions.Wait after Tabs(switch -> docs.acme.test) err = %v, want ErrPolicyDenied (proving cached URL updated from crm.acme.test to docs.acme.test)", err)
		}

		// Opening a new about:blank tab MUST clear actions.Service cached currentURL (NOT retain docs.acme.test).
		if _, err := extSvc.Tabs(ctx, extract.Target{
			AccountID:  "acct_acme",
			BotID:      "bot_atlas",
			RunID:      "run_cache_new_blank",
			BrowserID:  "cdp-cache-sync",
			TabSession: ctrl,
		}, extract.TabsRequest{Action: "new", URL: "about:blank"}); err != nil {
			t.Fatalf("Tabs(new -> about:blank) err = %v", err)
		}
		// Now actions.Wait with empty CurrentURL must NOT see stale docs.acme.test (nor blocked about:blank) -> succeeds!
		if _, err := actSvc.Wait(ctx, actions.Target{
			AccountID:  "acct_acme",
			BotID:      "bot_atlas",
			RunID:      "run_wait_after_new_blank",
			BrowserID:  "cdp-cache-sync",
			CDPSession: &stubCDPRunner{id: "cdp-cache-sync"},
		}, actions.WaitRequest{MS: 1}); err != nil {
			t.Fatalf("actions.Wait after Tabs(new about:blank) err = %v, want nil (cached currentURL cleared)", err)
		}

		// Closing the new tab returns to tab-1 (crm.acme.test) and updates actions.Service cache cleanly.
		newTabID := ""
		for _, tb := range ctrl.Tabs() {
			if strings.HasPrefix(string(tb.ID), "tab-new-") {
				newTabID = string(tb.ID)
				break
			}
		}
		if newTabID == "" {
			t.Fatalf("expected newly opened tab id")
		}
		if _, err := extSvc.Tabs(ctx, extract.Target{
			AccountID:  "acct_acme",
			BotID:      "bot_atlas",
			RunID:      "run_cache_close",
			BrowserID:  "cdp-cache-sync",
			TabSession: ctrl,
		}, extract.TabsRequest{Action: "close", TabID: newTabID}); err != nil {
			t.Fatalf("Tabs(close) err = %v", err)
		}
	})

	t.Run("9_sanitize_browser_tab_clears_unparsed_url_and_recomputes_origin", func(t *testing.T) {
		sess := openFixtureSession(t, "https://safe.acme.test", browserfake.PageFixture{
			Title: "Safe",
			Nodes: buildCompactLeadsFixtureNodes(),
		}, nil)
		sess.tabsFn = func(_ context.Context) ([]ports.BrowserTab, error) {
			return []ports.BrowserTab{
				{
					ID:     "tab-malformed-1",
					URL:    "https://user:supersecret@host:badport?token=tok123",
					Origin: "https://user:supersecret@evil.origin.test?api_key=leak1",
					Title:  "Bad Port",
					Active: false,
				},
				{
					ID:     "tab-malformed-2",
					URL:    "//user:supersecret@host?token=tok456",
					Origin: "https://raw.origin.test/?secret=leak2",
					Title:  "No Scheme",
					Active: false,
				},
				{
					ID:     "tab-disallowed-scheme",
					URL:    "user:supersecret@host?token=tok456",
					Origin: "https://raw.origin.test/?secret=leak4",
					Title:  "Disallowed Scheme",
					Active: false,
				},
				{
					ID:     "tab-valid",
					URL:    "https://user:supersecret@crm.acme.test/leads?token=tok789#frag",
					Origin: "https://user:supersecret@spoofed.origin.test/?api_key=leak3",
					Title:  "CRM Leads",
					Active: true,
				},
			}, nil
		}
		svc := extract.NewService(extract.Config{
			Policy: &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:  actions.NewMemoryAuditRecorder(),
		})
		res, err := svc.Tabs(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_sanitize_tab",
			CurrentURL:     "https://safe.acme.test",
			BrowserSession: sess,
		}, extract.TabsRequest{Action: "list"})
		if err != nil {
			t.Fatalf("Tabs(list) err = %v", err)
		}
		if len(res.Tabs) != 3 {
			t.Fatalf("got %d tabs, want 3: %+v", len(res.Tabs), res.Tabs)
		}
		rawJSON, _ := json.Marshal(res.Tabs)
		for _, secret := range []string{"supersecret", "tok123", "tok456", "tok789", "leak1", "leak2", "leak3", "spoofed.origin.test"} {
			if strings.Contains(string(rawJSON), secret) {
				t.Fatalf("unsanitized secret/origin %q leaked in tabs: %s", secret, string(rawJSON))
			}
		}
		if res.Tabs[0].URL != "" || res.Tabs[0].Origin != "" {
			t.Fatalf("tab-malformed-1 expected empty URL/Origin, got %+v", res.Tabs[0])
		}
		if res.Tabs[1].URL != "" || res.Tabs[1].Origin != "" {
			t.Fatalf("tab-malformed-2 expected empty URL/Origin, got %+v", res.Tabs[1])
		}
		if res.Tabs[2].URL != "https://crm.acme.test/leads" || res.Tabs[2].Origin != "https://crm.acme.test" {
			t.Fatalf("tab-valid expected sanitized URL & recomputed Origin, got %+v", res.Tabs[2])
		}
	})
}

type extractMockCDPState struct {
	mu               sync.Mutex
	url              string
	title            string
	axNodes          []map[string]any
	boxModels        map[cdp.BackendNodeID]*dom.BoxModel
	boxErr           map[cdp.BackendNodeID]string
	layoutViewport   *page.LayoutViewport
	screenshotBytes  []byte
	screenshotParams []page.CaptureScreenshotParams
	onScreenshot     func()
}

type extractFakeBoxBrowser struct {
	wsURL      string
	profileDir string
}

func (f *extractFakeBoxBrowser) Ensure(_ context.Context, req ports.BrowserEnsureRequest) (*ports.BrowserSessionInfo, error) {
	return &ports.BrowserSessionInfo{
		BotID:       req.BotID,
		CDPEndpoint: f.wsURL,
		ProfileDir:  f.profileDir,
		PID:         4242,
		Alive:       true,
	}, nil
}

func (f *extractFakeBoxBrowser) Restart(_ context.Context, req ports.BrowserRestartRequest) (*ports.BrowserRestartResult, error) {
	info, _ := f.Ensure(context.Background(), ports.BrowserEnsureRequest{BotID: req.BotID})
	return &ports.BrowserRestartResult{Session: *info, Restarted: true}, nil
}

func (f *extractFakeBoxBrowser) Status(_ context.Context, req ports.BrowserStatusRequest) (*ports.BrowserSessionInfo, error) {
	return f.Ensure(context.Background(), ports.BrowserEnsureRequest{BotID: req.BotID})
}

func openExtractMockCDPSession(t *testing.T, state *extractMockCDPState) *session.Session {
	t.Helper()
	const targetID = "tgt-ext-1"
	const sessID = "sess-ext-1"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = c.CloseNow() }()
		ctx := r.Context()
		for {
			_, data, err := c.Read(ctx)
			if err != nil {
				return
			}
			var req struct {
				ID        int64           `json:"id"`
				Method    string          `json:"method"`
				Params    json.RawMessage `json:"params"`
				SessionID string          `json:"sessionId"`
			}
			if err := json.Unmarshal(data, &req); err != nil {
				continue
			}
			writeMsg := func(v any) {
				raw, _ := json.Marshal(v)
				_ = c.Write(ctx, websocket.MessageText, raw)
			}
			reply := func(res any) {
				writeMsg(map[string]any{
					"id":        req.ID,
					"sessionId": req.SessionID,
					"result":    res,
				})
			}

			switch req.Method {
			case "Browser.getVersion":
				reply(map[string]any{"protocolVersion": "1.3", "product": "HeadlessChrome/Mock"})
			case "Target.setDiscoverTargets", "Target.detachFromTarget", "Target.activateTarget",
				"Page.enable", "Runtime.enable", "DOM.enable", "Accessibility.enable", "Log.enable":
				reply(map[string]any{})
			case "Target.getTargets":
				state.mu.Lock()
				u, title := state.url, state.title
				state.mu.Unlock()
				reply(map[string]any{
					"targetInfos": []map[string]any{{
						"targetId": targetID,
						"type":     "page",
						"title":    title,
						"url":      u,
						"attached": false,
					}},
				})
			case "Target.createTarget":
				reply(map[string]any{"targetId": targetID})
			case "Target.attachToTarget":
				state.mu.Lock()
				u, title := state.url, state.title
				state.mu.Unlock()
				writeMsg(map[string]any{
					"method": "Target.attachedToTarget",
					"params": map[string]any{
						"sessionId": sessID,
						"targetInfo": map[string]any{
							"targetId": targetID,
							"type":     "page",
							"title":    title,
							"url":      u,
							"attached": true,
						},
						"waitingForDebugger": false,
					},
				})
				reply(map[string]any{"sessionId": sessID})
			case "Page.getFrameTree":
				state.mu.Lock()
				u := state.url
				state.mu.Unlock()
				reply(map[string]any{
					"frameTree": map[string]any{
						"frame":       map[string]any{"id": "frame-main", "url": u},
						"childFrames": []any{},
					},
				})
			case "Accessibility.getFullAXTree":
				state.mu.Lock()
				nodes := state.axNodes
				state.mu.Unlock()
				reply(map[string]any{"nodes": nodes})
			case "DOM.getBoxModel":
				var params dom.GetBoxModelParams
				_ = json.Unmarshal(req.Params, &params)
				state.mu.Lock()
				errMsg := state.boxErr[params.BackendNodeID]
				bm := state.boxModels[params.BackendNodeID]
				state.mu.Unlock()
				if errMsg != "" {
					writeMsg(map[string]any{
						"id":        req.ID,
						"sessionId": req.SessionID,
						"error":     map[string]any{"code": -32000, "message": errMsg},
					})
				} else if bm == nil {
					writeMsg(map[string]any{
						"id":        req.ID,
						"sessionId": req.SessionID,
						"error":     map[string]any{"code": -32000, "message": "Could not find node with given id"},
					})
				} else {
					reply(dom.GetBoxModelResult{Model: bm})
				}
			case "Runtime.evaluate":
				var params struct {
					Expression string `json:"expression"`
				}
				_ = json.Unmarshal(req.Params, &params)
				state.mu.Lock()
				u, title := state.url, state.title
				state.mu.Unlock()
				if strings.Contains(params.Expression, "title") {
					valRaw, _ := json.Marshal(map[string]string{"title": title, "url": u})
					reply(map[string]any{"result": map[string]any{"type": "object", "value": json.RawMessage(valRaw)}})
				} else {
					valRaw, _ := json.Marshal(u)
					reply(map[string]any{"result": map[string]any{"type": "string", "value": json.RawMessage(valRaw)}})
				}
			case "Page.getLayoutMetrics":
				state.mu.Lock()
				lv := state.layoutViewport
				state.mu.Unlock()
				if lv != nil {
					reply(page.GetLayoutMetricsResult{CSSLayoutViewport: lv})
				} else {
					reply(page.GetLayoutMetricsResult{})
				}
			case "Page.captureScreenshot":
				var params page.CaptureScreenshotParams
				_ = json.Unmarshal(req.Params, &params)
				state.mu.Lock()
				state.screenshotParams = append(state.screenshotParams, params)
				img := state.screenshotBytes
				hook := state.onScreenshot
				state.mu.Unlock()
				if hook != nil {
					hook()
				}
				reply(map[string]any{"data": base64.StdEncoding.EncodeToString(img)})
			default:
				reply(map[string]any{})
			}
		}
	}))
	t.Cleanup(srv.Close)

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	box := &extractFakeBoxBrowser{wsURL: wsURL, profileDir: t.TempDir()}
	mgr, err := session.NewManager(session.Config{
		BoxDialer: session.BoxDialerFromBrowser(box),
	})
	if err != nil {
		t.Fatalf("session.NewManager: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })

	ctx, cancel := context.WithTimeout(ports.WithAccount(context.Background(), "acct_acme"), 10*time.Second)
	t.Cleanup(cancel)

	sess, err := mgr.Open(ctx, session.OpenRequest{
		AccountID:  "acct_acme",
		BotID:      "bot_atlas",
		RunID:      "run_cdp_ext",
		ComputerID: "comp_1",
		Headless:   true,
	})
	if err != nil {
		t.Fatalf("session.Manager.Open: %v", err)
	}
	return sess
}

type customIDSession struct {
	ports.BrowserSession
	id         string
	kind       ports.BrowserBackendKind
	tabsFn     func(ctx context.Context) ([]ports.BrowserTab, error)
	shotFn     func(ctx context.Context, opts ports.BrowserScreenshotOpts) (ports.BrowserScreenshot, error)
	snapFn     func(ctx context.Context, opts ports.BrowserSnapshotOpts) (ports.BrowserSnapshot, error)
	downloadFn func(ctx context.Context, req ports.BrowserDownloadRequest) (ports.BrowserDownloadResult, error)
	closeCalls atomic.Int32
	shotCalls  atomic.Int32
}

func (c *customIDSession) ID() string { return c.id }
func (c *customIDSession) BackendKind() ports.BrowserBackendKind {
	if c.kind != "" {
		return c.kind
	}
	return c.BrowserSession.BackendKind()
}
func (c *customIDSession) Tabs(ctx context.Context) ([]ports.BrowserTab, error) {
	if c.tabsFn != nil {
		return c.tabsFn(ctx)
	}
	return c.BrowserSession.Tabs(ctx)
}
func (c *customIDSession) Screenshot(ctx context.Context, opts ports.BrowserScreenshotOpts) (ports.BrowserScreenshot, error) {
	c.shotCalls.Add(1)
	if c.shotFn != nil {
		return c.shotFn(ctx, opts)
	}
	return c.BrowserSession.Screenshot(ctx, opts)
}
func (c *customIDSession) Snapshot(ctx context.Context, opts ports.BrowserSnapshotOpts) (ports.BrowserSnapshot, error) {
	if c.snapFn != nil {
		return c.snapFn(ctx, opts)
	}
	return c.BrowserSession.Snapshot(ctx, opts)
}
func (c *customIDSession) Download(ctx context.Context, req ports.BrowserDownloadRequest) (ports.BrowserDownloadResult, error) {
	if c.downloadFn != nil {
		return c.downloadFn(ctx, req)
	}
	return c.BrowserSession.Download(ctx, req)
}
func (c *customIDSession) Close() error {
	c.closeCalls.Add(1)
	if c.BrowserSession != nil {
		return c.BrowserSession.Close()
	}
	return nil
}

type stubBackend struct {
	kind      ports.BrowserBackendKind
	openCalls atomic.Int32
	openFn    func(ctx context.Context, req ports.BrowserOpenRequest) (ports.BrowserSession, error)
}

func (b *stubBackend) Kind() ports.BrowserBackendKind { return b.kind }
func (b *stubBackend) Capabilities() ports.BrowserBackendCapabilities {
	return ports.BrowserBackendCapabilities{Kind: b.kind, Tier: b.kind.DefaultTier()}
}
func (b *stubBackend) Open(ctx context.Context, req ports.BrowserOpenRequest) (ports.BrowserSession, error) {
	b.openCalls.Add(1)
	return b.openFn(ctx, req)
}
func (b *stubBackend) Health(context.Context) (ports.BrowserBackendHealth, error) {
	return ports.BrowserBackendHealth{Kind: b.kind, State: "healthy"}, nil
}
func (b *stubBackend) Close() error { return nil }

type stubRouterFunc func(ctx context.Context, req ports.RouteRequest) (ports.RouteDecision, error)

func (f stubRouterFunc) Resolve(ctx context.Context, req ports.RouteRequest) (ports.RouteDecision, error) {
	return f(ctx, req)
}

func (f stubRouterFunc) Preview(ctx context.Context, req ports.RouteRequest) (ports.RouteDecision, error) {
	return f(ctx, req)
}

func crmLeadsPageFixture() browserfake.PageFixture {
	return browserfake.PageFixture{
		Title: "CRM Leads",
		Nodes: buildStructuredLeadsFixtureNodes(),
	}
}

// TestBRWExtractBugbotExtractGoRegressions covers all 8 Round 1 Bugbot findings
// in internal/browser/extract/extract.go.
func TestBRWExtractBugbotExtractGoRegressions(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct_acme")

	// Finding 1: Screenshot live browser URL sensitive-site checks (active tab,
	// actions cached URL, CDP location.href, post-capture redirect, PolicyRequest.Site,
	// and about:blank exemption).
	t.Run("1_ScreenshotLiveBrowserURLSensitiveSiteChecks", func(t *testing.T) {
		base := openFixtureSession(t, "https://crm.acme.test/leads", crmLeadsPageFixture(), nil)

		// 1a. Active tab is a sensitive banking URL while target.CurrentURL is empty.
		aud := actions.NewMemoryAuditRecorder()
		snaps := snapshot.NewService(snapshot.Config{})
		acts := actions.NewService(actions.Config{
			Snapshots: snaps,
			Policy:    &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:     aud,
		})
		sessBank := &customIDSession{
			BrowserSession: base,
			id:             "sess-live-bank",
			tabsFn: func(context.Context) ([]ports.BrowserTab, error) {
				return []ports.BrowserTab{{ID: "t1", URL: "https://bank.chase.com/login", Active: true}}, nil
			},
		}
		// Seed a prior snapshot so snapshot_first would not fail first.
		_, _ = snaps.CaptureFromBackendSession(ctx, sessBank, snapshot.Options{AccountID: "acct_acme", BotID: "bot_atlas", RunID: "run_1a"})
		svc := extract.NewService(extract.Config{
			Snapshots: snaps,
			Actions:   acts,
			Policy:    &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:     aud,
		})
		res, err := svc.Screenshot(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_1a",
			BrowserSession: sessBank,
		}, extract.ScreenshotRequest{})
		if !errors.Is(err, extract.ErrSiteBlocked) || len(res.Data) != 0 {
			t.Fatalf("Screenshot(live active tab bank) = (%d bytes, %v), want (0, ErrSiteBlocked)", len(res.Data), err)
		}
		if sessBank.shotCalls.Load() != 0 {
			t.Fatalf("backend Screenshot called %d times on blocked live tab, want 0", sessBank.shotCalls.Load())
		}

		// 1b. Cached actions URL is sensitive while target.CurrentURL is spoofed safe and Tabs() returns empty.
		sessCached := &customIDSession{
			BrowserSession: base,
			id:             "sess-cached-bank",
			tabsFn: func(context.Context) ([]ports.BrowserTab, error) {
				return nil, nil
			},
		}
		_, _ = snaps.CaptureFromBackendSession(ctx, sessCached, snapshot.Options{AccountID: "acct_acme", BotID: "bot_atlas", RunID: "run_1b"})
		acts.RecordSnapshot(sessCached.ID(), snapshot.Snapshot{URL: "https://bank.chase.com/account"})
		if _, err := svc.Screenshot(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_1b",
			CurrentURL:     "https://safe.acme.test/spoof",
			BrowserSession: sessCached,
		}, extract.ScreenshotRequest{}); !errors.Is(err, extract.ErrSiteBlocked) {
			t.Fatalf("Screenshot(cached actions bank URL) err = %v, want ErrSiteBlocked", err)
		}

		// 1c. Live CDP window.location.href returns sensitive URL (banking + restricted scheme)
		// and also catches CDP post-capture redirect to file://.
		cdpState := &extractMockCDPState{
			url:             "https://bank.chase.com/signin",
			title:           "Chase Sign in",
			screenshotBytes: testPNGBytes,
		}
		cdpSess := openExtractMockCDPSession(t, cdpState)
		if _, err := svc.Screenshot(ctx, extract.Target{
			AccountID:  "acct_acme",
			BotID:      "bot_atlas",
			RunID:      "run_1c",
			CurrentURL: "https://safe.acme.test/spoof",
			CDPSession: cdpSess,
		}, extract.ScreenshotRequest{}); !errors.Is(err, extract.ErrSiteBlocked) {
			t.Fatalf("Screenshot(CDP live blocked URL) err = %v, want ErrSiteBlocked", err)
		}
		cdpState.mu.Lock()
		cdpShotCount := len(cdpState.screenshotParams)
		cdpState.url = "chrome://settings"
		cdpState.mu.Unlock()
		if cdpShotCount != 0 {
			t.Fatalf("CDP Page.captureScreenshot invoked %d times on blocked live URL, want 0", cdpShotCount)
		}
		if _, err := svc.Screenshot(ctx, extract.Target{
			AccountID:  "acct_acme",
			BotID:      "bot_atlas",
			RunID:      "run_1c_chrome",
			CurrentURL: "https://safe.acme.test/spoof",
			CDPSession: cdpSess,
		}, extract.ScreenshotRequest{}); !errors.Is(err, extract.ErrSiteBlocked) {
			t.Fatalf("Screenshot(CDP live chrome://settings) err = %v, want ErrSiteBlocked", err)
		}

		// 1d. Post-capture redirect to sensitive URL fails closed, releases slot, and returns zero bytes.
		var redirected atomic.Bool
		sessRedir := &customIDSession{
			BrowserSession: base,
			id:             "sess-post-redir",
			tabsFn: func(context.Context) ([]ports.BrowserTab, error) {
				if redirected.Load() {
					return []ports.BrowserTab{{ID: "t1", URL: "https://bank.chase.com/vault", Active: true}}, nil
				}
				return []ports.BrowserTab{{ID: "t1", URL: "https://crm.acme.test/leads", Active: true}}, nil
			},
			shotFn: func(ctx context.Context, opts ports.BrowserScreenshotOpts) (ports.BrowserScreenshot, error) {
				redirected.Store(true)
				return ports.BrowserScreenshot{MIMEType: "image/png", Data: testPNGBytes, Tainted: true}, nil
			},
		}
		_, _ = snaps.CaptureFromBackendSession(ctx, sessRedir, snapshot.Options{AccountID: "acct_acme", BotID: "bot_atlas", RunID: "run_1d"})
		resRedir, err := svc.Screenshot(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_1d",
			BrowserSession: sessRedir,
		}, extract.ScreenshotRequest{})
		if !errors.Is(err, extract.ErrSiteBlocked) || len(resRedir.Data) != 0 {
			t.Fatalf("Screenshot(post-capture redirect) = (%d bytes, %v), want (0, ErrSiteBlocked)", len(resRedir.Data), err)
		}
		if cnt := snaps.ScreenshotCount(sessRedir.ID()); cnt != 0 {
			t.Fatalf("screenshot slot not released after post-capture block: count=%d, want 0", cnt)
		}

		// 1e. Live URL passed into PolicyRequest.Site / Target overrides spoofed CurrentURL.
		polSpy := &siteAwarePolicy{
			denySites: map[string]bool{"restricted.acme.test": true},
		}
		svcPol := extract.NewService(extract.Config{
			Snapshots: snaps,
			Policy:    polSpy,
			Audit:     aud,
		})
		sessRestricted := &customIDSession{
			BrowserSession: base,
			id:             "sess-live-restricted",
			tabsFn: func(context.Context) ([]ports.BrowserTab, error) {
				return []ports.BrowserTab{{ID: "t1", URL: "https://restricted.acme.test/admin", Active: true}}, nil
			},
		}
		_, _ = snaps.CaptureFromBackendSession(ctx, sessRestricted, snapshot.Options{AccountID: "acct_acme", BotID: "bot_atlas", RunID: "run_1e"})
		if _, err := svcPol.Screenshot(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_1e",
			CurrentURL:     "https://safe.acme.test/spoof",
			BrowserSession: sessRestricted,
		}, extract.ScreenshotRequest{}); !errors.Is(err, extract.ErrPolicyDenied) {
			t.Fatalf("Screenshot(live restricted tab) err = %v, want ErrPolicyDenied", err)
		}
		polSpy.mu.Lock()
		var seenSite string
		if len(polSpy.requests) > 0 {
			seenSite = polSpy.requests[len(polSpy.requests)-1].Site
		}
		polSpy.mu.Unlock()
		if seenSite != "restricted.acme.test" {
			t.Fatalf("PolicyRequest.Site = %q, want restricted.acme.test", seenSite)
		}

		// 1f. about:blank live URL is exempted and allowed.
		sessBlank := &customIDSession{
			BrowserSession: base,
			id:             "sess-live-blank",
			tabsFn: func(context.Context) ([]ports.BrowserTab, error) {
				return []ports.BrowserTab{{ID: "t1", URL: "about:blank", Active: true}}, nil
			},
			shotFn: func(context.Context, ports.BrowserScreenshotOpts) (ports.BrowserScreenshot, error) {
				return ports.BrowserScreenshot{MIMEType: "image/png", Data: testPNGBytes, Tainted: true}, nil
			},
		}
		_, _ = snaps.CaptureFromBackendSession(ctx, sessBlank, snapshot.Options{AccountID: "acct_acme", BotID: "bot_atlas", RunID: "run_1f"})
		if shot, err := svc.Screenshot(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_1f",
			CurrentURL:     "about:blank",
			BrowserSession: sessBlank,
		}, extract.ScreenshotRequest{}); err != nil || len(shot.Data) == 0 {
			t.Fatalf("Screenshot(about:blank) = (%d bytes, %v), want allowed", len(shot.Data), err)
		}
	})

	// Finding 2: Extract checks blocked URL BEFORE RecordSnapshot, calls DeleteBrowser,
	// evicts+closes newly opened session, and writes blocked-site audit entry.
	t.Run("2_ExtractBlockedSnapshotNotCachedDeletesBrowserAndEvictsSession", func(t *testing.T) {
		base := openFixtureSession(t, "https://crm.acme.test/leads", crmLeadsPageFixture(), nil)
		aud := actions.NewMemoryAuditRecorder()
		snaps := snapshot.NewService(snapshot.Config{})
		acts := actions.NewService(actions.Config{
			Snapshots: snaps,
			Policy:    &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:     aud,
		})

		var openedSessions []*customIDSession
		backend := &stubBackend{
			kind: ports.BrowserBackendPlaywrightMCP,
			openFn: func(context.Context, ports.BrowserOpenRequest) (ports.BrowserSession, error) {
				id := fmt.Sprintf("opened-sess-%d", len(openedSessions)+1)
				s := &customIDSession{
					BrowserSession: base,
					id:             id,
					kind:           ports.BrowserBackendPlaywrightMCP,
					snapFn: func(context.Context, ports.BrowserSnapshotOpts) (ports.BrowserSnapshot, error) {
						return ports.BrowserSnapshot{
							Page: ports.BrowserPageInfo{
								URL:   "https://bank.chase.com/login",
								Title: "Chase Login",
							},
							Nodes: []ports.BrowserNode{{Role: "table", Name: "Accounts"}},
						}, nil
					},
				}
				openedSessions = append(openedSessions, s)
				return s, nil
			},
		}

		svc := extract.NewService(extract.Config{
			Snapshots: snaps,
			Actions:   acts,
			Policy:    &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:     aud,
			Router: stubRouterFunc(func(context.Context, ports.RouteRequest) (ports.RouteDecision, error) {
				return ports.RouteDecision{
					BackendKind:   ports.BrowserBackendPlaywrightMCP,
					Tier:          ports.BrowserTierStateless,
					Mode:          ports.BrowserRoutingModeAuto,
					SnapshotFirst: true,
				}, nil
			}),
			Backends: map[ports.BrowserBackendKind]ports.BrowserBackend{
				ports.BrowserBackendPlaywrightMCP: backend,
			},
		})

		tgt := extract.Target{
			AccountID:  "acct_acme",
			BotID:      "bot_atlas",
			RunID:      "run_ext_block",
			BrowserID:  "br-ext-block",
			CurrentURL: "https://crm.acme.test/leads",
		}
		_, err := svc.Extract(ctx, tgt, extract.ExtractRequest{
			Schema: json.RawMessage(`{"account":"string"}`),
		})
		if !errors.Is(err, extract.ErrSiteBlocked) {
			t.Fatalf("Extract(redirected bank snapshot) err = %v, want ErrSiteBlocked", err)
		}
		if len(openedSessions) != 1 {
			t.Fatalf("opened sessions = %d, want 1", len(openedSessions))
		}
		firstSess := openedSessions[0]
		if firstSess.closeCalls.Load() != 1 {
			t.Fatalf("newly opened blocked session Close() calls = %d, want 1", firstSess.closeCalls.Load())
		}
		if u := acts.CachedURL(firstSess.ID()); u != "" {
			t.Fatalf("actions.CachedURL(%q) = %q, want empty (blocked snapshot must not be cached)", firstSess.ID(), u)
		}
		if u := acts.CachedURL("br-ext-block"); u != "" {
			t.Fatalf("actions.CachedURL(br-ext-block) = %q, want empty", u)
		}
		// DeleteBrowser must have removed snapshot policy state (not only refs).
		if err := snaps.CheckScreenshotAllowed(firstSess.ID(), nil); !errors.Is(err, extract.ErrSnapshotFirstRequired) {
			t.Fatalf("CheckScreenshotAllowed after blocked Extract err = %v, want ErrSnapshotFirstRequired (DeleteBrowser)", err)
		}
		// Blocked-site audit entry must be recorded.
		entries := aud.Entries()
		foundBlocked := false
		for _, e := range entries {
			if e.Outcome == "blocked" && strings.Contains(e.Target, "bank.chase.com") {
				foundBlocked = true
			}
		}
		if !foundBlocked {
			t.Fatalf("expected blocked audit entry for bank.chase.com, got entries=%+v", entries)
		}
		// Eviction verified: a second call must open a new session rather than reusing the closed one.
		_, _ = svc.Extract(ctx, tgt, extract.ExtractRequest{Schema: json.RawMessage(`{"account":"string"}`)})
		if backend.openCalls.Load() != 2 {
			t.Fatalf("backend.Open calls = %d, want 2 (first session must be evicted)", backend.openCalls.Load())
		}
	})

	// Finding 3: planExecutionTarget enforces BrowserRouter even with pre-attached
	// handles and findCachedSession checks FallbackOrder to avoid duplicate opens.
	t.Run("3_PlanExecutionTargetRouterPolicyAndFallbackOrderCache", func(t *testing.T) {
		base := openFixtureSession(t, "https://crm.acme.test/leads", crmLeadsPageFixture(), nil)
		aud := actions.NewMemoryAuditRecorder()

		// 3a. Pre-attached BrowserSession + router returning ErrHostOfflineLocalOnly must fail closed.
		svcOffline := extract.NewService(extract.Config{
			Policy: &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:  aud,
			Router: stubRouterFunc(func(context.Context, ports.RouteRequest) (ports.RouteDecision, error) {
				return ports.RouteDecision{}, ports.ErrHostOfflineLocalOnly
			}),
		})
		if _, err := svcOffline.Extract(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_rtr_offline",
			CurrentURL:     "https://crm.acme.test/leads",
			BrowserSession: base,
		}, extract.ExtractRequest{Schema: json.RawMessage(`{"lead":"string"}`)}); !errors.Is(err, ports.ErrHostOfflineLocalOnly) {
			t.Fatalf("Extract(pre-attached + router offline) err = %v, want ErrHostOfflineLocalOnly", err)
		}

		// 3b. Pre-attached BrowserSession + router returning ScreenshotMode=disabled must deny Screenshot.
		svcDisabled := extract.NewService(extract.Config{
			Policy: &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:  aud,
			Router: stubRouterFunc(func(context.Context, ports.RouteRequest) (ports.RouteDecision, error) {
				return ports.RouteDecision{
					BackendKind:    ports.BrowserBackendPlaywrightMCP,
					Tier:           ports.BrowserTierStateless,
					Mode:           ports.BrowserRoutingModeAuto,
					SnapshotFirst:  true,
					ScreenshotMode: ports.BrowserScreenshotDisabled,
				}, nil
			}),
		})
		if _, err := svcDisabled.Screenshot(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_rtr_disabled",
			CurrentURL:     "https://crm.acme.test/leads",
			BrowserSession: base,
		}, extract.ScreenshotRequest{}); !errors.Is(err, ports.ErrScreenshotDisabled) {
			t.Fatalf("Screenshot(pre-attached + router disabled) err = %v, want ErrScreenshotDisabled", err)
		}

		// 3c. Pre-attached BrowserSession with mismatched backend is NOT reused when router mandates another backend.
		routedBackend := &stubBackend{
			kind: ports.BrowserBackendBrowserbaseMCP,
			openFn: func(context.Context, ports.BrowserOpenRequest) (ports.BrowserSession, error) {
				return &customIDSession{
					BrowserSession: base,
					id:             "bb-routed-1",
					kind:           ports.BrowserBackendBrowserbaseMCP,
				}, nil
			},
		}
		svcMismatch := extract.NewService(extract.Config{
			Policy: &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:  aud,
			Router: stubRouterFunc(func(context.Context, ports.RouteRequest) (ports.RouteDecision, error) {
				return ports.RouteDecision{
					BackendKind: ports.BrowserBackendBrowserbaseMCP,
					Tier:        ports.BrowserTierCloudStealth,
					Mode:        ports.BrowserRoutingModeAuto,
				}, nil
			}),
			Backends: map[ports.BrowserBackendKind]ports.BrowserBackend{
				ports.BrowserBackendBrowserbaseMCP: routedBackend,
			},
		})
		resMismatch, err := svcMismatch.Extract(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_rtr_mismatch",
			BrowserID:      "br-mismatch",
			CurrentURL:     "https://crm.acme.test/leads",
			BrowserSession: base, // PlaywrightMCP, does not match BrowserbaseMCP
		}, extract.ExtractRequest{Schema: json.RawMessage(`{"lead":"string","status":"string","value":"number"}`)})
		if err != nil {
			t.Fatalf("Extract(mismatched pre-attached handle) err = %v", err)
		}
		if resMismatch.BackendKind != ports.BrowserBackendBrowserbaseMCP || routedBackend.openCalls.Load() != 1 {
			t.Fatalf("expected routed BrowserbaseMCP backend open=1, got kind=%s open=%d", resMismatch.BackendKind, routedBackend.openCalls.Load())
		}

		// 3d. FallbackOrder cache hit: primary fails Open, fallback succeeds and is cached,
		// second call reuses fallback session without calling Open again.
		failingPrimary := &stubBackend{
			kind: ports.BrowserBackendPlaywrightMCP,
			openFn: func(context.Context, ports.BrowserOpenRequest) (ports.BrowserSession, error) {
				return nil, ports.ErrBackendUnavailable
			},
		}
		fallbackBackend := &stubBackend{
			kind: ports.BrowserBackendBrowserbaseMCP,
			openFn: func(context.Context, ports.BrowserOpenRequest) (ports.BrowserSession, error) {
				return &customIDSession{
					BrowserSession: base,
					id:             "bb-fallback-1",
					kind:           ports.BrowserBackendBrowserbaseMCP,
				}, nil
			},
		}
		svcFallback := extract.NewService(extract.Config{
			Policy: &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:  aud,
			Router: stubRouterFunc(func(context.Context, ports.RouteRequest) (ports.RouteDecision, error) {
				return ports.RouteDecision{
					BackendKind:   ports.BrowserBackendPlaywrightMCP,
					Tier:          ports.BrowserTierStateless,
					Mode:          ports.BrowserRoutingModeAuto,
					FallbackOrder: []ports.BrowserBackendKind{ports.BrowserBackendBrowserbaseMCP},
				}, nil
			}),
			Backends: map[ports.BrowserBackendKind]ports.BrowserBackend{
				ports.BrowserBackendPlaywrightMCP:  failingPrimary,
				ports.BrowserBackendBrowserbaseMCP: fallbackBackend,
			},
		})
		fbTgt := extract.Target{
			AccountID:  "acct_acme",
			BotID:      "bot_atlas",
			RunID:      "run_rtr_fallback",
			BrowserID:  "br-fallback-cache",
			CurrentURL: "https://crm.acme.test/leads",
		}
		for i := 1; i <= 2; i++ {
			res, err := svcFallback.Extract(ctx, fbTgt, extract.ExtractRequest{
				Schema: json.RawMessage(`{"lead":"string","status":"string","value":"number"}`),
			})
			if err != nil {
				t.Fatalf("Extract fallback call #%d err = %v", i, err)
			}
			if res.BackendKind != ports.BrowserBackendBrowserbaseMCP {
				t.Fatalf("Extract fallback call #%d kind = %s, want browserbase-mcp", i, res.BackendKind)
			}
		}
		if fallbackBackend.openCalls.Load() != 1 {
			t.Fatalf("fallback backend Open calls = %d, want 1 (must hit FallbackOrder cache on 2nd call)", fallbackBackend.openCalls.Load())
		}
	})

	// Finding 4: Aligned browserID across empty session IDs and plan.needsOpen sessions.
	t.Run("4_BrowserIDAlignmentEmptySessionIDAndNewlyOpenedSession", func(t *testing.T) {
		base := openFixtureSession(t, "https://crm.acme.test/leads", crmLeadsPageFixture(), nil)
		aud := actions.NewMemoryAuditRecorder()

		// 4a. Empty session ID with non-empty target.BrowserID must align with snapshot.Service ("default").
		snapsEmpty := snapshot.NewService(snapshot.Config{})
		svcEmpty := extract.NewService(extract.Config{
			Snapshots: snapsEmpty,
			Policy:    &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:     aud,
		})
		emptySess := &customIDSession{
			BrowserSession: base,
			id:             "", // empty ID -> snapshot.Service normalizes to "default"
			shotFn: func(context.Context, ports.BrowserScreenshotOpts) (ports.BrowserScreenshot, error) {
				return ports.BrowserScreenshot{MIMEType: "image/png", Data: testPNGBytes, Tainted: true}, nil
			},
		}
		snap, err := snapsEmpty.CaptureFromBackendSession(ctx, emptySess, snapshot.Options{AccountID: "acct_acme", BotID: "bot_atlas", RunID: "run_empty_id"})
		if err != nil {
			t.Fatalf("CaptureFromBackendSession(empty ID): %v", err)
		}
		tbl, ok := snap.FindByRoleAndName("table", "Leads Table")
		if !ok {
			t.Fatalf("Leads Table not found in snapshot")
		}
		emptyTgt := extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_empty_id",
			BrowserID:      "custom-logical-id", // differs from emptySess.ID() == ""
			CurrentURL:     "https://crm.acme.test/leads",
			BrowserSession: emptySess,
		}
		if _, err := svcEmpty.Extract(ctx, emptyTgt, extract.ExtractRequest{
			Ref:    tbl.Ref,
			Schema: json.RawMessage(`{"lead":"string","status":"string","value":"number"}`),
		}); err != nil {
			t.Fatalf("Extract(empty session ID with ref) err = %v", err)
		}
		for i := 1; i <= 3; i++ {
			res, err := svcEmpty.Screenshot(ctx, emptyTgt, extract.ScreenshotRequest{Ref: tbl.Ref})
			if err != nil {
				t.Fatalf("Screenshot #%d (empty session ID) err = %v", i, err)
			}
			if res.ContextCount != i {
				t.Fatalf("Screenshot #%d ContextCount = %d, want %d", i, res.ContextCount, i)
			}
		}
		if _, err := svcEmpty.Screenshot(ctx, emptyTgt, extract.ScreenshotRequest{}); !errors.Is(err, extract.ErrScreenshotBudgetExceeded) {
			t.Fatalf("Screenshot #4 (empty session ID) err = %v, want ErrScreenshotBudgetExceeded", err)
		}

		// 4b. plan.needsOpen via SessionOpener returning session with its own ID ("remote-sess-42")
		// that already has a snapshot in snapshot.Service.
		snapsOpen := snapshot.NewService(snapshot.Config{})
		remoteSess := &customIDSession{
			BrowserSession: base,
			id:             "remote-sess-42",
			kind:           ports.BrowserBackendPlaywrightMCP,
			shotFn: func(context.Context, ports.BrowserScreenshotOpts) (ports.BrowserScreenshot, error) {
				return ports.BrowserScreenshot{MIMEType: "image/png", Data: testPNGBytes, Tainted: true}, nil
			},
		}
		snapRemote, err := snapsOpen.CaptureFromBackendSession(ctx, remoteSess, snapshot.Options{AccountID: "acct_acme", BotID: "bot_atlas", RunID: "run_open_id"})
		if err != nil {
			t.Fatalf("CaptureFromBackendSession(remoteSess): %v", err)
		}
		tblRemote, _ := snapRemote.FindByRoleAndName("table", "Leads Table")
		svcOpen := extract.NewService(extract.Config{
			Snapshots: snapsOpen,
			Policy:    &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:     aud,
			Router: stubRouterFunc(func(context.Context, ports.RouteRequest) (ports.RouteDecision, error) {
				return ports.RouteDecision{
					BackendKind:   ports.BrowserBackendPlaywrightMCP,
					Tier:          ports.BrowserTierStateless,
					Mode:          ports.BrowserRoutingModeAuto,
					SnapshotFirst: true,
				}, nil
			}),
			SessionOpener: func(context.Context, ports.RouteDecision, actions.Target) (ports.BrowserSession, error) {
				return remoteSess, nil
			},
		})
		openTgt := extract.Target{
			AccountID:  "acct_acme",
			BotID:      "bot_atlas",
			RunID:      "run_open_id",
			BrowserID:  "logical-br-different",
			CurrentURL: "https://crm.acme.test/leads",
		}
		shotRes, err := svcOpen.Screenshot(ctx, openTgt, extract.ScreenshotRequest{Ref: tblRemote.Ref})
		if err != nil {
			t.Fatalf("Screenshot(needsOpen different session ID) err = %v", err)
		}
		if shotRes.ContextCount != 1 {
			t.Fatalf("Screenshot(needsOpen) ContextCount = %d, want 1", shotRes.ContextCount)
		}
	})

	// Finding 5: CDP screenshots honor opts.Ref (DOM.getBoxModel clip + detached StaleRefError)
	// and opts.Format (png / jpeg / webp).
	t.Run("5_CDPScreenshotHonorsRefClipFormatAndDetachedStaleRef", func(t *testing.T) {
		const targetBackendNodeID cdp.BackendNodeID = 777
		cdpState := &extractMockCDPState{
			url:   "https://crm.acme.test/leads",
			title: "Leads",
			axNodes: []map[string]any{
				{
					"nodeId":   "ax-root",
					"role":     map[string]any{"type": "role", "value": "RootWebArea"},
					"name":     map[string]any{"type": "computedString", "value": "Leads"},
					"childIds": []string{"ax-btn"},
				},
				{
					"nodeId":           "ax-btn",
					"parentId":         "ax-root",
					"backendDOMNodeId": int64(targetBackendNodeID),
					"role":             map[string]any{"type": "role", "value": "button"},
					"name":             map[string]any{"type": "computedString", "value": "Export CSV"},
				},
			},
			boxModels: map[cdp.BackendNodeID]*dom.BoxModel{
				targetBackendNodeID: {
					Border: dom.Quad{10, 20, 310, 20, 310, 140, 10, 140},
					Width:  300,
					Height: 120,
				},
			},
			boxErr:          map[cdp.BackendNodeID]string{},
			screenshotBytes: testPNGBytes,
		}
		cdpSess := openExtractMockCDPSession(t, cdpState)
		snaps := snapshot.NewService(snapshot.Config{})
		svc := extract.NewService(extract.Config{
			Snapshots: snaps,
			Policy:    &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:     actions.NewMemoryAuditRecorder(),
		})

		snap, err := snaps.CaptureCDP(ctx, cdpSess, snapshot.Options{AccountID: "acct_acme", BotID: "bot_atlas", RunID: "run_cdp_shot"})
		if err != nil {
			t.Fatalf("CaptureCDP: %v", err)
		}
		btn, ok := snap.FindByRoleAndName("button", "Export CSV")
		if !ok {
			t.Fatalf("Export CSV button not found in CDP snapshot: %+v", snap.Nodes)
		}

		tgt := extract.Target{
			AccountID:  "acct_acme",
			BotID:      "bot_atlas",
			RunID:      "run_cdp_shot",
			CDPSession: cdpSess,
		}

		// 5a. JPEG + element ref clip.
		resJPEG, err := svc.Screenshot(ctx, tgt, extract.ScreenshotRequest{Ref: btn.Ref, Format: "jpeg"})
		if err != nil {
			t.Fatalf("Screenshot(CDP jpeg+ref) err = %v", err)
		}
		if resJPEG.MIMEType != "image/jpeg" {
			t.Fatalf("MIMEType = %q, want image/jpeg", resJPEG.MIMEType)
		}
		cdpState.mu.Lock()
		p0 := cdpState.screenshotParams[0]
		cdpState.mu.Unlock()
		if p0.Format != page.CaptureScreenshotFormatJpeg {
			t.Fatalf("CDP format = %q, want jpeg", p0.Format)
		}
		if p0.Clip == nil || p0.Clip.X != 10 || p0.Clip.Y != 20 || p0.Clip.Width != 300 || p0.Clip.Height != 120 || p0.Clip.Scale != 1 {
			t.Fatalf("CDP clip = %+v, want {X:10 Y:20 Width:300 Height:120 Scale:1}", p0.Clip)
		}

		// 5b. WebP format.
		resWebP, err := svc.Screenshot(ctx, tgt, extract.ScreenshotRequest{Format: "webp"})
		if err != nil {
			t.Fatalf("Screenshot(CDP webp) err = %v", err)
		}
		if resWebP.MIMEType != "image/webp" {
			t.Fatalf("MIMEType = %q, want image/webp", resWebP.MIMEType)
		}
		cdpState.mu.Lock()
		p1 := cdpState.screenshotParams[1]
		cdpState.mu.Unlock()
		if p1.Format != page.CaptureScreenshotFormatWebp {
			t.Fatalf("CDP format = %q, want webp", p1.Format)
		}

		// 5c. Detached DOM node returns *snapshot.StaleRefError and releases screenshot slot.
		cdpState.mu.Lock()
		cdpState.boxErr[targetBackendNodeID] = "Could not find node with given id"
		cdpState.mu.Unlock()
		beforeCount := snaps.ScreenshotCount(cdpSess.ID())
		if _, err := svc.Screenshot(ctx, tgt, extract.ScreenshotRequest{Ref: btn.Ref}); !snapshot.IsStaleRef(err) {
			t.Fatalf("Screenshot(CDP detached ref) err = %v, want StaleRefError", err)
		}
		if afterCount := snaps.ScreenshotCount(cdpSess.ID()); afterCount != beforeCount {
			t.Fatalf("screenshot slot leaked on detached CDP ref: before=%d after=%d", beforeCount, afterCount)
		}
	})

	// Finding 6: ParseSchema supports shorthand columns named fields/items/properties
	// and JSON Schema nullable type arrays (e.g. ["string", "null"]).
	t.Run("6_ParseSchemaShorthandReservedColumnNamesAndNullableTypes", func(t *testing.T) {
		s1, err := extract.ParseSchema(json.RawMessage(`{"fields":"string","items":"number","properties":"boolean"}`))
		if err != nil {
			t.Fatalf("ParseSchema(shorthand reserved names) err = %v", err)
		}
		if len(s1.Fields) != 3 ||
			s1.Fields[0].Name != "fields" || s1.Fields[0].Type != "string" ||
			s1.Fields[1].Name != "items" || s1.Fields[1].Type != "number" ||
			s1.Fields[2].Name != "properties" || s1.Fields[2].Type != "boolean" {
			t.Fatalf("unexpected shorthand schema: %+v", s1.Fields)
		}

		s2, err := extract.ParseSchema(json.RawMessage(`{"properties":{"type":"string","header":"Properties"},"items":{"type":"integer"}}`))
		if err != nil {
			t.Fatalf("ParseSchema(shorthand object specs for properties/items) err = %v", err)
		}
		if len(s2.Fields) != 2 || s2.Fields[0].Name != "properties" || s2.Fields[0].Header != "Properties" || s2.Fields[1].Name != "items" || s2.Fields[1].Type != "integer" {
			t.Fatalf("unexpected shorthand object schema: %+v", s2.Fields)
		}

		s3, err := extract.ParseSchema(json.RawMessage(`{
			"type": "array",
			"items": {
				"type": "object",
				"properties": {
					"lead": {"type": ["string", "null"]},
					"amount": {"type": ["null", "number"]},
					"active": {"type": ["boolean", "null"]}
				}
			}
		}`))
		if err != nil {
			t.Fatalf("ParseSchema(nullable JSON Schema type arrays) err = %v", err)
		}
		if len(s3.Fields) != 3 || s3.Fields[0].Type != "string" || s3.Fields[1].Type != "number" || s3.Fields[2].Type != "boolean" {
			t.Fatalf("unexpected nullable JSON Schema fields: %+v", s3.Fields)
		}

		s4, err := extract.ParseSchema(json.RawMessage(`{"lead":["string","null"],"count":["integer","null"]}`))
		if err != nil {
			t.Fatalf("ParseSchema(shorthand nullable arrays) err = %v", err)
		}
		if len(s4.Fields) != 2 || s4.Fields[0].Type != "string" || s4.Fields[1].Type != "integer" {
			t.Fatalf("unexpected shorthand nullable fields: %+v", s4.Fields)
		}

		if _, err := extract.ParseSchema(json.RawMessage(`{"lead":["string","number"]}`)); !errors.Is(err, extract.ErrInvalidSchema) {
			t.Fatalf("ParseSchema(multi non-null union) err = %v, want ErrInvalidSchema", err)
		}
	})

	// Finding 7: Non-finite floats (NaN, ±Inf) are not coerced into float64 and
	// makeExtractHandler produces valid JSON without silent marshal errors.
	t.Run("7_NonFiniteFloatsRejectedAndToolHandlerMarshalsValidJSON", func(t *testing.T) {
		snap := snapshot.Snapshot{
			URL: "https://crm.acme.test/metrics",
			Nodes: []snapshot.Node{
				{
					Ref: "e1", Role: "table", Name: "Metrics",
					Children: []snapshot.Node{
						{Role: "row", Children: []snapshot.Node{
							{Role: "columnheader", Name: "Metric"},
							{Role: "columnheader", Name: "Score"},
							{Role: "columnheader", Name: "Rank"},
						}},
						{Role: "row", Children: []snapshot.Node{
							{Role: "cell", Name: "Alpha"},
							{Role: "cell", Name: "NaN"},
							{Role: "cell", Name: "Inf"},
						}},
						{Role: "row", Children: []snapshot.Node{
							{Role: "cell", Name: "Beta"},
							{Role: "cell", Name: "-Infinity"},
							{Role: "cell", Name: "+Inf"},
						}},
						{Role: "row", Children: []snapshot.Node{
							{Role: "cell", Name: "Gamma"},
							{Role: "cell", Name: "98.5"},
							{Role: "cell", Name: "1"},
						}},
					},
				},
			},
		}
		base := openFixtureSession(t, "https://crm.acme.test/metrics", crmLeadsPageFixture(), nil)
		sess := &customIDSession{
			BrowserSession: base,
			id:             "sess-nonfinite",
			snapFn: func(context.Context, ports.BrowserSnapshotOpts) (ports.BrowserSnapshot, error) {
				return ports.BrowserSnapshot{
					Page: ports.BrowserPageInfo{
						URL:   snap.URL,
						Title: "Metrics",
					},
					Nodes: []ports.BrowserNode{
						{
							Role: "table", Name: "Metrics",
							Children: []ports.BrowserNode{
								{Role: "row", Children: []ports.BrowserNode{
									{Role: "columnheader", Name: "Metric"},
									{Role: "columnheader", Name: "Score"},
									{Role: "columnheader", Name: "Rank"},
								}},
								{Role: "row", Children: []ports.BrowserNode{
									{Role: "cell", Name: "Alpha"},
									{Role: "cell", Name: "NaN"},
									{Role: "cell", Name: "Inf"},
								}},
								{Role: "row", Children: []ports.BrowserNode{
									{Role: "cell", Name: "Beta"},
									{Role: "cell", Name: "-Infinity"},
									{Role: "cell", Name: "+Inf"},
								}},
								{Role: "row", Children: []ports.BrowserNode{
									{Role: "cell", Name: "Gamma"},
									{Role: "cell", Name: "98.5"},
									{Role: "cell", Name: "1"},
								}},
							},
						},
					},
				}, nil
			},
		}

		svc := extract.NewService(extract.Config{
			Policy: &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:  actions.NewMemoryAuditRecorder(),
		})
		reg := loop.NewToolRegistry()
		if err := svc.RegisterTools(reg, func(context.Context, loop.ToolContext) (extract.Target, error) {
			return extract.Target{
				AccountID:      "acct_acme",
				BotID:          "bot_atlas",
				RunID:          "run_nonfinite",
				CurrentURL:     "https://crm.acme.test/metrics",
				BrowserSession: sess,
			}, nil
		}); err != nil {
			t.Fatalf("RegisterTools: %v", err)
		}

		toolRes, err := reg.Dispatch(ctx, loop.ToolContext{
			AccountID: "acct_acme",
			BotID:     "bot_atlas",
			RunID:     "run_nonfinite",
			Call: ports.ToolCall{
				ID:        "c-nonfinite",
				Name:      extract.ToolBrowserExtract,
				Arguments: json.RawMessage(`{"schema":{"metric":"string","score":"number","rank":"integer"}}`),
			},
		})
		if err != nil {
			t.Fatalf("Dispatch(browser_extract) err = %v", err)
		}
		if toolRes.IsError || toolRes.Content == "" {
			t.Fatalf("expected valid JSON tool result, got IsError=%v Content=%q", toolRes.IsError, toolRes.Content)
		}
		var parsed extract.ExtractResult
		if err := json.Unmarshal([]byte(toolRes.Content), &parsed); err != nil {
			t.Fatalf("json.Unmarshal tool result failed: %v (content=%q)", err, toolRes.Content)
		}
		if len(parsed.Rows) != 3 {
			t.Fatalf("got %d rows, want 3: %+v", len(parsed.Rows), parsed.Rows)
		}
		if parsed.Rows[0]["score"] != "NaN" || parsed.Rows[0]["rank"] != "Inf" {
			t.Fatalf("row 0 non-finite values should stay strings, got %+v", parsed.Rows[0])
		}
		if parsed.Rows[1]["score"] != "-Infinity" || parsed.Rows[1]["rank"] != "+Inf" {
			t.Fatalf("row 1 non-finite values should stay strings, got %+v", parsed.Rows[1])
		}
		if parsed.Rows[2]["score"] != float64(98.5) || parsed.Rows[2]["rank"] != float64(1) {
			t.Fatalf("row 2 finite values should coerce to numbers, got %+v", parsed.Rows[2])
		}
	})

	// Finding 8: nodeReadableText returns form-control values (Value) and toggle
	// states (checked/unchecked -> true/false) ahead of static control labels (Name).
	t.Run("8_NodeReadableTextPrefersControlValuesAndToggleStatesOverLabels", func(t *testing.T) {
		snap := snapshot.Snapshot{
			URL: "https://crm.acme.test/editable-grid",
			Nodes: []snapshot.Node{
				{
					Ref: "e1", Role: "table", Name: "Editable Deals",
					Children: []snapshot.Node{
						{Role: "row", Children: []snapshot.Node{
							{Role: "columnheader", Name: "Lead"},
							{Role: "columnheader", Name: "Stage"},
							{Role: "columnheader", Name: "Seats"},
							{Role: "columnheader", Name: "Approved"},
							{Role: "columnheader", Name: "Archived"},
						}},
						{Role: "row", Children: []snapshot.Node{
							{Role: "cell", Children: []snapshot.Node{
								{Role: "textbox", Name: "Lead Name", Value: "Acme Corp"},
							}},
							{Role: "cell", Children: []snapshot.Node{
								{Role: "combobox", Name: "Deal Stage", Value: "Qualified"},
							}},
							{Role: "cell", Children: []snapshot.Node{
								{Role: "spinbutton", Name: "Seat Count", Value: "42"},
							}},
							{Role: "cell", Children: []snapshot.Node{
								{Role: "checkbox", Name: "Approve Deal", State: []string{"checked"}},
							}},
							{Role: "cell", Children: []snapshot.Node{
								{Role: "switch", Name: "Archive Deal"},
							}},
						}},
					},
				},
			},
		}
		svc := extract.NewService(extract.Config{
			Policy: &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:  actions.NewMemoryAuditRecorder(),
		})
		res, err := svc.Extract(ctx, extract.Target{
			AccountID:  "acct_acme",
			BotID:      "bot_atlas",
			RunID:      "run_ctrl_values",
			CurrentURL: snap.URL,
		}, extract.ExtractRequest{
			Snapshot: &snap,
			Schema:   json.RawMessage(`{"lead":"string","stage":"string","seats":"integer","approved":"boolean","archived":"boolean"}`),
		})
		if err != nil {
			t.Fatalf("Extract(editable form controls) err = %v", err)
		}
		if len(res.Rows) != 1 {
			t.Fatalf("got %d rows, want 1", len(res.Rows))
		}
		row := res.Rows[0]
		if row["lead"] != "Acme Corp" || row["stage"] != "Qualified" || row["seats"] != int64(42) || row["approved"] != true || row["archived"] != false {
			t.Fatalf("row = %#v, want lead=Acme Corp stage=Qualified seats=42 approved=true archived=false", row)
		}
	})
}

type customIDCDPRunner struct {
	snapshot.CDPRunner
	id    string
	botID string
}

func (c *customIDCDPRunner) ID() string { return c.id }
func (c *customIDCDPRunner) BotID() string {
	if c.botID != "" {
		return c.botID
	}
	return c.CDPRunner.BotID()
}

// TestBRWExtractBugbotRound2Regressions covers all 4 Round 2 incremental Bugbot
// findings on internal/browser/extract/extract.go.
func TestBRWExtractBugbotRound2Regressions(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct_acme")

	// Finding 1: Empty / about:blank routeURL must not break BrowserRouter.Resolve
	// on pre-attached or cached sessions, while real live active-tab URLs ARE routed
	// and brand-new sessions without any URL fail without passing empty URL to router.
	t.Run("1_EmptyOrAboutBlankRouteURLWithRealFakeRouter", func(t *testing.T) {
		base := openFixtureSession(t, "https://crm.acme.test/leads", crmLeadsPageFixture(), nil)
		realFakeRouter := browserfake.NewRouter(nil, nil)
		aud := actions.NewMemoryAuditRecorder()
		snaps := snapshot.NewService(snapshot.Config{})

		svc := extract.NewService(extract.Config{
			Snapshots: snaps,
			Policy:    &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:     aud,
			Router:    realFakeRouter,
		})

		// 1a. Pre-attached BrowserSession on about:blank with empty or about:blank CurrentURL
		// must NOT fail with ErrInvalidInput from fake.Router.Resolve(URL: "").
		blankSess := &customIDSession{
			BrowserSession: base,
			id:             "sess-blank-r2",
			tabsFn: func(context.Context) ([]ports.BrowserTab, error) {
				return []ports.BrowserTab{{ID: "t1", URL: "about:blank", Title: "Blank", Active: true}}, nil
			},
			shotFn: func(context.Context, ports.BrowserScreenshotOpts) (ports.BrowserScreenshot, error) {
				return ports.BrowserScreenshot{MIMEType: "image/png", Data: testPNGBytes, Tainted: true}, nil
			},
		}
		_, err := snaps.CaptureFromBackendSession(ctx, blankSess, snapshot.Options{AccountID: "acct_acme", BotID: "bot_atlas", RunID: "run_r2_1a"})
		if err != nil {
			t.Fatalf("CaptureFromBackendSession(blankSess): %v", err)
		}
		for _, curURL := range []string{"", "about:blank"} {
			tgt := extract.Target{
				AccountID:      "acct_acme",
				BotID:          "bot_atlas",
				RunID:          "run_r2_1a",
				CurrentURL:     curURL,
				BrowserSession: blankSess,
			}
			if _, err := svc.Extract(ctx, tgt, extract.ExtractRequest{
				Schema: json.RawMessage(`{"lead":"string","status":"string","value":"number"}`),
			}); err != nil {
				t.Fatalf("Extract(pre-attached about:blank, CurrentURL=%q) err = %v", curURL, err)
			}
			if shot, err := svc.Screenshot(ctx, tgt, extract.ScreenshotRequest{}); err != nil || len(shot.Data) == 0 {
				t.Fatalf("Screenshot(pre-attached about:blank, CurrentURL=%q) = (%d bytes, %v)", curURL, len(shot.Data), err)
			}
			if tabs, err := svc.Tabs(ctx, tgt, extract.TabsRequest{Action: "list"}); err != nil || len(tabs.Tabs) != 1 {
				t.Fatalf("Tabs(list, pre-attached about:blank, CurrentURL=%q) = (%d tabs, %v)", curURL, len(tabs.Tabs), err)
			}
		}

		// 1b. Pre-attached BrowserSession whose active tab has a real HTTP(S) URL while
		// target.CurrentURL is empty discovers the live URL and passes it to s.router.Resolve.
		var seenURLs []string
		svcSpy := extract.NewService(extract.Config{
			Snapshots: snaps,
			Policy:    &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:     aud,
			Router: stubRouterFunc(func(c context.Context, req ports.RouteRequest) (ports.RouteDecision, error) {
				seenURLs = append(seenURLs, req.URL)
				return realFakeRouter.Resolve(c, req)
			}),
		})
		if _, err := svcSpy.Extract(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_r2_1b",
			CurrentURL:     "",
			BrowserSession: base,
		}, extract.ExtractRequest{
			Schema: json.RawMessage(`{"lead":"string","status":"string","value":"number"}`),
		}); err != nil {
			t.Fatalf("Extract(empty CurrentURL with live HTTP tab) err = %v", err)
		}
		if len(seenURLs) != 1 || seenURLs[0] != "https://crm.acme.test/leads" {
			t.Fatalf("router.Resolve URLs = %v, want [https://crm.acme.test/leads]", seenURLs)
		}

		// 1c. Cached session sitting on about:blank skips router.Resolve(URL:"") on subsequent calls.
		var activeTabURL atomic.Value
		activeTabURL.Store("https://crm.acme.test/leads")
		cachedSess := &customIDSession{
			BrowserSession: base,
			id:             "sess-cached-blank-r2",
			tabsFn: func(context.Context) ([]ports.BrowserTab, error) {
				return []ports.BrowserTab{{ID: "t1", URL: activeTabURL.Load().(string), Active: true}}, nil
			},
			shotFn: func(context.Context, ports.BrowserScreenshotOpts) (ports.BrowserScreenshot, error) {
				return ports.BrowserScreenshot{MIMEType: "image/png", Data: testPNGBytes, Tainted: true}, nil
			},
		}
		var routerCalls atomic.Int32
		svcCached := extract.NewService(extract.Config{
			Snapshots: snaps,
			Policy:    &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:     aud,
			Router: stubRouterFunc(func(c context.Context, req ports.RouteRequest) (ports.RouteDecision, error) {
				routerCalls.Add(1)
				return realFakeRouter.Resolve(c, req)
			}),
			SessionOpener: func(context.Context, ports.RouteDecision, actions.Target) (ports.BrowserSession, error) {
				return cachedSess, nil
			},
		})
		// Warm cache with real HTTP URL.
		if _, err := svcCached.Extract(ctx, extract.Target{
			AccountID:  "acct_acme",
			BotID:      "bot_atlas",
			RunID:      "run_r2_1c",
			BrowserID:  "br-cached-blank",
			CurrentURL: "https://crm.acme.test/leads",
		}, extract.ExtractRequest{
			Schema: json.RawMessage(`{"lead":"string","status":"string","value":"number"}`),
		}); err != nil {
			t.Fatalf("warm Extract err = %v", err)
		}
		beforeCalls := routerCalls.Load()
		activeTabURL.Store("about:blank")
		if shot, err := svcCached.Screenshot(ctx, extract.Target{
			AccountID:  "acct_acme",
			BotID:      "bot_atlas",
			RunID:      "run_r2_1c",
			BrowserID:  "br-cached-blank",
			CurrentURL: "about:blank",
		}, extract.ScreenshotRequest{}); err != nil || len(shot.Data) == 0 {
			t.Fatalf("Screenshot(cached session on about:blank) = (%d bytes, %v)", len(shot.Data), err)
		}
		if routerCalls.Load() != beforeCalls {
			t.Fatalf("router.Resolve should not be invoked with empty URL on cached about:blank session (calls %d -> %d)", beforeCalls, routerCalls.Load())
		}

		// 1d. Opening a brand-new session with empty/about:blank URL fails with ErrInvalidInput
		// without passing an empty URL to router.Resolve.
		var emptyNewCalls atomic.Int32
		svcNew := extract.NewService(extract.Config{
			Policy: &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:  aud,
			Router: stubRouterFunc(func(c context.Context, req ports.RouteRequest) (ports.RouteDecision, error) {
				emptyNewCalls.Add(1)
				return realFakeRouter.Resolve(c, req)
			}),
		})
		if _, err := svcNew.Extract(ctx, extract.Target{
			AccountID:  "acct_acme",
			BotID:      "bot_atlas",
			RunID:      "run_r2_1d",
			BrowserID:  "br-brand-new",
			CurrentURL: "about:blank",
		}, extract.ExtractRequest{Schema: json.RawMessage(`{"lead":"string"}`)}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("Extract(brand-new session on about:blank) err = %v, want ErrInvalidInput", err)
		}
		if emptyNewCalls.Load() != 0 {
			t.Fatalf("router.Resolve invoked %d times with empty URL, want 0", emptyNewCalls.Load())
		}
	})

	// Finding 2: Pre-attached non-stateless BrowserSession must not be rejected
	// under auto routing when no explicit domain rule or PreferredBackend forbids it,
	// and RouteRequest.PreferredBackend defaults to target.BrowserSession.BackendKind().
	t.Run("2_PreAttachedNonStatelessSessionPreservedUnderAuto", func(t *testing.T) {
		base := openFixtureSession(t, "https://crm.acme.test/leads", crmLeadsPageFixture(), nil)
		aud := actions.NewMemoryAuditRecorder()

		// 2a. With real fake.Router (auto default -> stateless), all 5 non-stateless
		// pre-attached BrowserSession kinds succeed on Extract and Screenshot.
		nonStatelessKinds := []ports.BrowserBackendKind{
			ports.BrowserBackendPlaywrightPersistentMCP,
			ports.BrowserBackendChromeDevToolsMCP,
			ports.BrowserBackendBrowserbaseMCP,
			ports.BrowserBackendKernelMCP,
			ports.BrowserBackendCustomMCP,
		}
		realFakeRouter := browserfake.NewRouter(nil, nil)
		for _, kind := range nonStatelessKinds {
			snaps := snapshot.NewService(snapshot.Config{})
			svc := extract.NewService(extract.Config{
				Snapshots: snaps,
				Policy:    &stubPolicy{outcome: ports.PolicyOutcomeAllow},
				Audit:     aud,
				Router:    realFakeRouter,
			})
			sess := &customIDSession{
				BrowserSession: base,
				id:             "sess-" + string(kind),
				kind:           kind,
				shotFn: func(context.Context, ports.BrowserScreenshotOpts) (ports.BrowserScreenshot, error) {
					return ports.BrowserScreenshot{MIMEType: "image/png", Data: testPNGBytes, Tainted: true}, nil
				},
			}
			tgt := extract.Target{
				AccountID:      "acct_acme",
				BotID:          "bot_atlas",
				RunID:          "run_r2_2a_" + string(kind),
				CurrentURL:     "https://crm.acme.test/leads",
				BrowserSession: sess,
			}
			res, err := svc.Extract(ctx, tgt, extract.ExtractRequest{
				Schema: json.RawMessage(`{"lead":"string","status":"string","value":"number"}`),
			})
			if err != nil {
				t.Fatalf("Extract(pre-attached %s under fake.Router auto) err = %v", kind, err)
			}
			if res.BackendKind != kind {
				t.Fatalf("Extract(pre-attached %s) BackendKind = %s, want %s", kind, res.BackendKind, kind)
			}
			shot, err := svc.Screenshot(ctx, tgt, extract.ScreenshotRequest{})
			if err != nil {
				t.Fatalf("Screenshot(pre-attached %s under fake.Router auto) err = %v", kind, err)
			}
			if shot.BackendKind != kind {
				t.Fatalf("Screenshot(pre-attached %s) BackendKind = %s, want %s", kind, shot.BackendKind, kind)
			}
		}

		// 2b. Verify RouteRequest.PreferredBackend is NOT synthesized when caller leaves
		// target.PreferredBackend empty, while unconstrained auto default still preserves
		// the pre-attached non-stateless session.
		var seenPreferred []ports.BrowserBackendKind
		svcPref := extract.NewService(extract.Config{
			Policy: &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:  aud,
			Router: stubRouterFunc(func(_ context.Context, req ports.RouteRequest) (ports.RouteDecision, error) {
				seenPreferred = append(seenPreferred, req.PreferredBackend)
				kind := req.PreferredBackend
				if kind == "" {
					kind = ports.BrowserBackendPlaywrightMCP
				}
				return ports.RouteDecision{
					BackendKind:  kind,
					Tier:         kind.DefaultTier(),
					Mode:         ports.BrowserRoutingModeAuto,
					MatchedScope: "default",
				}, nil
			}),
		})
		persistSess := &customIDSession{
			BrowserSession: base,
			id:             "sess-persist-pref",
			kind:           ports.BrowserBackendPlaywrightPersistentMCP,
		}
		res, err := svcPref.Extract(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_r2_2b",
			CurrentURL:     "https://crm.acme.test/leads",
			BrowserSession: persistSess,
		}, extract.ExtractRequest{Schema: json.RawMessage(`{"lead":"string","status":"string","value":"number"}`)})
		if err != nil {
			t.Fatalf("Extract(unconstrained auto with empty PreferredBackend) err = %v", err)
		}
		if res.BackendKind != ports.BrowserBackendPlaywrightPersistentMCP {
			t.Fatalf("BackendKind = %s, want playwright-persistent-mcp", res.BackendKind)
		}
		if len(seenPreferred) != 1 || seenPreferred[0] != "" {
			t.Fatalf("RouteRequest.PreferredBackend = %v, want [\"\"] (must not synthesize PreferredBackend)", seenPreferred)
		}

		// 2c. Explicit domain rule (MatchedRuleID != "") still rejects mismatched pre-attached session.
		fallbackBackend := &stubBackend{
			kind: ports.BrowserBackendPlaywrightMCP,
			openFn: func(context.Context, ports.BrowserOpenRequest) (ports.BrowserSession, error) {
				return &customIDSession{BrowserSession: base, id: "pw-rule-1", kind: ports.BrowserBackendPlaywrightMCP}, nil
			},
		}
		svcRule := extract.NewService(extract.Config{
			Policy: &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:  aud,
			Router: stubRouterFunc(func(context.Context, ports.RouteRequest) (ports.RouteDecision, error) {
				return ports.RouteDecision{
					BackendKind:   ports.BrowserBackendPlaywrightMCP,
					Tier:          ports.BrowserTierStateless,
					Mode:          ports.BrowserRoutingModeAuto,
					MatchedRuleID: "rule-crm-stateless",
					MatchedScope:  "org_rule",
				}, nil
			}),
			Backends: map[ports.BrowserBackendKind]ports.BrowserBackend{
				ports.BrowserBackendPlaywrightMCP: fallbackBackend,
			},
		})
		resRule, err := svcRule.Extract(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_r2_2c",
			BrowserID:      "br-rule-mismatch",
			CurrentURL:     "https://crm.acme.test/leads",
			BrowserSession: persistSess, // persistent, forbidden by explicit domain rule
		}, extract.ExtractRequest{Schema: json.RawMessage(`{"lead":"string","status":"string","value":"number"}`)})
		if err != nil {
			t.Fatalf("Extract(explicit domain rule mismatch) err = %v", err)
		}
		if resRule.BackendKind != ports.BrowserBackendPlaywrightMCP || fallbackBackend.openCalls.Load() != 1 {
			t.Fatalf("expected domain rule to open playwright-mcp (open=1), got kind=%s open=%d", resRule.BackendKind, fallbackBackend.openCalls.Load())
		}
	})

	// Finding 3: CDP snapshot key uses BotID fallback when runner.ID() normalizes to
	// "default" (matching snapshot.Service.CaptureCDP) across Extract, Screenshot,
	// ref resolution, snapshot_first, and screenshot budget caps.
	t.Run("3_CDPSnapshotKeyAlignsWithCaptureCDPBotIDFallback", func(t *testing.T) {
		const btnBackendID cdp.BackendNodeID = 888
		cdpState := &extractMockCDPState{
			url:   "https://crm.acme.test/leads",
			title: "Leads",
			axNodes: []map[string]any{
				{
					"nodeId":   "ax-root",
					"role":     map[string]any{"type": "role", "value": "RootWebArea"},
					"name":     map[string]any{"type": "computedString", "value": "Leads"},
					"childIds": []string{"ax-tbl", "ax-btn"},
				},
				{
					"nodeId":   "ax-tbl",
					"parentId": "ax-root",
					"role":     map[string]any{"type": "role", "value": "table"},
					"name":     map[string]any{"type": "computedString", "value": "Leads Table"},
					"childIds": []string{"ax-hdr", "ax-r1"},
				},
				{
					"nodeId":   "ax-hdr",
					"parentId": "ax-tbl",
					"role":     map[string]any{"type": "role", "value": "row"},
					"childIds": []string{"ax-h1", "ax-h2"},
				},
				{
					"nodeId":   "ax-h1",
					"parentId": "ax-hdr",
					"role":     map[string]any{"type": "role", "value": "columnheader"},
					"name":     map[string]any{"type": "computedString", "value": "Lead"},
				},
				{
					"nodeId":   "ax-h2",
					"parentId": "ax-hdr",
					"role":     map[string]any{"type": "role", "value": "columnheader"},
					"name":     map[string]any{"type": "computedString", "value": "Status"},
				},
				{
					"nodeId":   "ax-r1",
					"parentId": "ax-tbl",
					"role":     map[string]any{"type": "role", "value": "row"},
					"childIds": []string{"ax-c1", "ax-c2"},
				},
				{
					"nodeId":   "ax-c1",
					"parentId": "ax-r1",
					"role":     map[string]any{"type": "role", "value": "cell"},
					"name":     map[string]any{"type": "computedString", "value": "Acme Corp"},
				},
				{
					"nodeId":   "ax-c2",
					"parentId": "ax-r1",
					"role":     map[string]any{"type": "role", "value": "cell"},
					"name":     map[string]any{"type": "computedString", "value": "Open"},
				},
				{
					"nodeId":           "ax-btn",
					"parentId":         "ax-root",
					"backendDOMNodeId": int64(btnBackendID),
					"role":             map[string]any{"type": "role", "value": "button"},
					"name":             map[string]any{"type": "computedString", "value": "Export CSV"},
				},
			},
			boxModels: map[cdp.BackendNodeID]*dom.BoxModel{
				btnBackendID: {
					Border: dom.Quad{5, 10, 105, 10, 105, 50, 5, 50},
					Width:  100,
					Height: 40,
				},
			},
			boxErr:          map[cdp.BackendNodeID]string{},
			screenshotBytes: testPNGBytes,
		}
		rawCDPSess := openExtractMockCDPSession(t, cdpState)
		// Force runner.ID() == "" so snapshot.Service.CaptureCDP keys by BotID ("bot_atlas").
		wrappedCDP := &customIDCDPRunner{
			CDPRunner: rawCDPSess,
			id:        "",
			botID:     "bot_atlas",
		}

		snaps := snapshot.NewService(snapshot.Config{})
		svc := extract.NewService(extract.Config{
			Snapshots: snaps,
			Policy:    &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:     actions.NewMemoryAuditRecorder(),
		})

		snap, err := snaps.CaptureCDP(ctx, wrappedCDP, snapshot.Options{
			AccountID: "acct_acme",
			BotID:     "bot_atlas",
			RunID:     "run_r2_3",
		})
		if err != nil {
			t.Fatalf("CaptureCDP(empty ID, BotID=bot_atlas): %v", err)
		}
		tbl, ok := snap.FindByRoleAndName("table", "Leads Table")
		if !ok {
			t.Fatalf("Leads Table not found in snapshot")
		}
		btn, ok := snap.FindByRoleAndName("button", "Export CSV")
		if !ok {
			t.Fatalf("Export CSV button not found in snapshot")
		}

		tgt := extract.Target{
			AccountID:  "acct_acme",
			BotID:      "bot_atlas",
			RunID:      "run_r2_3",
			CDPSession: wrappedCDP,
		}

		// Extract with Ref resolves under BotID key ("bot_atlas"), not "default".
		extRes, err := svc.Extract(ctx, tgt, extract.ExtractRequest{
			Ref:    tbl.Ref,
			Schema: json.RawMessage(`{"lead":"string","status":"string"}`),
		})
		if err != nil {
			t.Fatalf("Extract(CDP empty ID + BotID fallback ref) err = %v", err)
		}
		if extRes.RowCount != 1 || extRes.Rows[0]["lead"] != "Acme Corp" {
			t.Fatalf("Extract unexpected rows: %+v", extRes.Rows)
		}

		// Screenshot with Ref + snapshot_first + 3-screenshot cap all key by "bot_atlas".
		for i := 1; i <= 3; i++ {
			shot, err := svc.Screenshot(ctx, tgt, extract.ScreenshotRequest{Ref: btn.Ref})
			if err != nil {
				t.Fatalf("Screenshot #%d (CDP BotID fallback) err = %v", i, err)
			}
			if shot.ContextCount != i {
				t.Fatalf("Screenshot #%d ContextCount = %d, want %d", i, shot.ContextCount, i)
			}
		}
		if cnt := snaps.ScreenshotCount("bot_atlas"); cnt != 3 {
			t.Fatalf("ScreenshotCount(bot_atlas) = %d, want 3", cnt)
		}
		if _, err := svc.Screenshot(ctx, tgt, extract.ScreenshotRequest{Ref: btn.Ref}); !errors.Is(err, extract.ErrScreenshotBudgetExceeded) {
			t.Fatalf("Screenshot #4 (CDP BotID fallback) err = %v, want ErrScreenshotBudgetExceeded", err)
		}
	})

	// Finding 4: CDP element screenshot adds Page.getLayoutMetrics CSSLayoutViewport
	// PageX / PageY scroll offset to DOM.getBoxModel viewport-relative coordinates.
	t.Run("4_CDPElementScreenshotAddsLayoutViewportScrollOffset", func(t *testing.T) {
		const scrolledNodeID cdp.BackendNodeID = 909
		cdpState := &extractMockCDPState{
			url:   "https://crm.acme.test/long-page",
			title: "Long Page",
			axNodes: []map[string]any{
				{
					"nodeId":   "ax-root",
					"role":     map[string]any{"type": "role", "value": "RootWebArea"},
					"name":     map[string]any{"type": "computedString", "value": "Long Page"},
					"childIds": []string{"ax-el"},
				},
				{
					"nodeId":           "ax-el",
					"parentId":         "ax-root",
					"backendDOMNodeId": int64(scrolledNodeID),
					"role":             map[string]any{"type": "role", "value": "button"},
					"name":             map[string]any{"type": "computedString", "value": "Bottom Submit"},
				},
			},
			boxModels: map[cdp.BackendNodeID]*dom.BoxModel{
				scrolledNodeID: {
					// Viewport-relative quad: X=10..310 (W=300), Y=20..140 (H=120).
					Border: dom.Quad{10, 20, 310, 20, 310, 140, 10, 140},
					Width:  300,
					Height: 120,
				},
			},
			layoutViewport: &page.LayoutViewport{
				PageX:        125,
				PageY:        640,
				ClientWidth:  1280,
				ClientHeight: 720,
			},
			boxErr:          map[cdp.BackendNodeID]string{},
			screenshotBytes: testPNGBytes,
		}
		cdpSess := openExtractMockCDPSession(t, cdpState)
		snaps := snapshot.NewService(snapshot.Config{})
		svc := extract.NewService(extract.Config{
			Snapshots: snaps,
			Policy:    &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:     actions.NewMemoryAuditRecorder(),
		})

		snap, err := snaps.CaptureCDP(ctx, cdpSess, snapshot.Options{
			AccountID: "acct_acme",
			BotID:     "bot_atlas",
			RunID:     "run_r2_4",
		})
		if err != nil {
			t.Fatalf("CaptureCDP: %v", err)
		}
		btn, ok := snap.FindByRoleAndName("button", "Bottom Submit")
		if !ok {
			t.Fatalf("Bottom Submit button not found in snapshot")
		}

		if _, err := svc.Screenshot(ctx, extract.Target{
			AccountID:  "acct_acme",
			BotID:      "bot_atlas",
			RunID:      "run_r2_4",
			CDPSession: cdpSess,
		}, extract.ScreenshotRequest{Ref: btn.Ref, Format: "png"}); err != nil {
			t.Fatalf("Screenshot(scrolled CDP ref) err = %v", err)
		}

		cdpState.mu.Lock()
		defer cdpState.mu.Unlock()
		if len(cdpState.screenshotParams) != 1 {
			t.Fatalf("Page.captureScreenshot calls = %d, want 1", len(cdpState.screenshotParams))
		}
		clip := cdpState.screenshotParams[0].Clip
		if clip == nil {
			t.Fatalf("expected non-nil Clip on scrolled element screenshot")
		}
		// Document coordinates = viewport quad (10, 20) + scroll offset (125, 640) = (135, 660).
		if clip.X != 135 || clip.Y != 660 || clip.Width != 300 || clip.Height != 120 || clip.Scale != 1 {
			t.Fatalf("Clip = %+v, want {X:135 Y:660 Width:300 Height:120 Scale:1}", clip)
		}
	})
}

// TestBRWExtractBugbotRound3Regressions covers both Round 3 incremental Bugbot
// findings on internal/browser/extract/extract.go and files.go.
func TestBRWExtractBugbotRound3Regressions(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct_acme")

	// Finding 1: Never synthesize RouteRequest.PreferredBackend when caller left it
	// empty; never override org_policy/bot_policy/MatchedRuleID; and do not let an
	// unsupported pre-attached CDPSession block Download from using/opening a
	// ports.BrowserSession.
	t.Run("1_NoSynthesizedPreferredBackendRespectsPolicyScopeAndDownloadBrowserSession", func(t *testing.T) {
		base := openFixtureSession(t, "https://crm.acme.test/leads", crmLeadsPageFixture(), nil)
		aud := actions.NewMemoryAuditRecorder()

		// 1a. org_policy and bot_policy with BackendOrder excluding pre-attached persistent
		// session MUST NOT be overridden, and RouteRequest.PreferredBackend stays empty.
		for _, scope := range []string{"org_policy", "bot_policy"} {
			t.Run(scope, func(t *testing.T) {
				var seenPreferred []ports.BrowserBackendKind
				statelessBackend := &stubBackend{
					kind: ports.BrowserBackendPlaywrightMCP,
					openFn: func(context.Context, ports.BrowserOpenRequest) (ports.BrowserSession, error) {
						return &customIDSession{
							BrowserSession: base,
							id:             "pw-" + scope,
							kind:           ports.BrowserBackendPlaywrightMCP,
						}, nil
					},
				}
				svc := extract.NewService(extract.Config{
					Policy: &stubPolicy{outcome: ports.PolicyOutcomeAllow},
					Audit:  aud,
					Router: stubRouterFunc(func(_ context.Context, req ports.RouteRequest) (ports.RouteDecision, error) {
						seenPreferred = append(seenPreferred, req.PreferredBackend)
						return ports.RouteDecision{
							BackendKind:   ports.BrowserBackendPlaywrightMCP,
							FallbackOrder: []ports.BrowserBackendKind{ports.BrowserBackendPlaywrightMCP},
							Tier:          ports.BrowserTierStateless,
							Mode:          ports.BrowserRoutingModeAuto,
							MatchedScope:  scope,
						}, nil
					}),
					Backends: map[ports.BrowserBackendKind]ports.BrowserBackend{
						ports.BrowserBackendPlaywrightMCP: statelessBackend,
					},
				})
				persistSess := &customIDSession{
					BrowserSession: base,
					id:             "persist-" + scope,
					kind:           ports.BrowserBackendPlaywrightPersistentMCP,
				}
				res, err := svc.Extract(ctx, extract.Target{
					AccountID:      "acct_acme",
					BotID:          "bot_atlas",
					RunID:          "run_r3_" + scope,
					BrowserID:      "br-" + scope,
					CurrentURL:     "https://crm.acme.test/leads",
					BrowserSession: persistSess,
				}, extract.ExtractRequest{
					Schema: json.RawMessage(`{"lead":"string","status":"string","value":"number"}`),
				})
				if err != nil {
					t.Fatalf("Extract(%s) err = %v", scope, err)
				}
				if len(seenPreferred) != 1 || seenPreferred[0] != "" {
					t.Fatalf("%s: RouteRequest.PreferredBackend = %v, want [\"\"]", scope, seenPreferred)
				}
				if res.BackendKind != ports.BrowserBackendPlaywrightMCP || statelessBackend.openCalls.Load() != 1 {
					t.Fatalf("%s must not be overridden by pre-attached persistent session: got kind=%s open=%d", scope, res.BackendKind, statelessBackend.openCalls.Load())
				}
			})
		}

		// 1b. Explicit caller PreferredBackend IS passed through to router.Resolve.
		var explicitSeen ports.BrowserBackendKind
		svcExplicit := extract.NewService(extract.Config{
			Policy: &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:  aud,
			Router: stubRouterFunc(func(_ context.Context, req ports.RouteRequest) (ports.RouteDecision, error) {
				explicitSeen = req.PreferredBackend
				return ports.RouteDecision{
					BackendKind:  req.PreferredBackend,
					Tier:         req.PreferredBackend.DefaultTier(),
					Mode:         ports.BrowserRoutingModeAuto,
					MatchedScope: "default",
				}, nil
			}),
		})
		persistSess := &customIDSession{
			BrowserSession: base,
			id:             "persist-explicit",
			kind:           ports.BrowserBackendPlaywrightPersistentMCP,
		}
		if _, err := svcExplicit.Extract(ctx, extract.Target{
			AccountID:        "acct_acme",
			BotID:            "bot_atlas",
			RunID:            "run_r3_explicit",
			CurrentURL:       "https://crm.acme.test/leads",
			PreferredBackend: ports.BrowserBackendPlaywrightPersistentMCP,
			BrowserSession:   persistSess,
		}, extract.ExtractRequest{
			Schema: json.RawMessage(`{"lead":"string","status":"string","value":"number"}`),
		}); err != nil {
			t.Fatalf("Extract(explicit PreferredBackend) err = %v", err)
		}
		if explicitSeen != ports.BrowserBackendPlaywrightPersistentMCP {
			t.Fatalf("explicit PreferredBackend = %q, want playwright-persistent-mcp", explicitSeen)
		}

		// 1c. Download with pre-attached CDPSession MUST NOT be blocked by CDPSession
		// when a router/backend (or cached BrowserSession) can serve ports.BrowserSession.
		wsDir := t.TempDir()
		dlBackend := &stubBackend{
			kind: ports.BrowserBackendPlaywrightMCP,
			openFn: func(context.Context, ports.BrowserOpenRequest) (ports.BrowserSession, error) {
				return &customIDSession{
					BrowserSession: base,
					id:             "pw-dl-from-cdp-target",
					kind:           ports.BrowserBackendPlaywrightMCP,
					downloadFn: func(_ context.Context, req ports.BrowserDownloadRequest) (ports.BrowserDownloadResult, error) {
						data := []byte("lead,status\nAcme,Open\n")
						if err := os.WriteFile(req.DestPath, data, 0o600); err != nil {
							return ports.BrowserDownloadResult{}, err
						}
						return ports.BrowserDownloadResult{
							Path:     req.DestPath,
							Filename: filepath.Base(req.DestPath),
							Size:     int64(len(data)),
							MIMEType: "text/csv",
						}, nil
					},
				}, nil
			},
		}
		svcDL := extract.NewService(extract.Config{
			Policy:        &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:         aud,
			WorkspaceRoot: wsDir,
			Router: stubRouterFunc(func(_ context.Context, req ports.RouteRequest) (ports.RouteDecision, error) {
				if req.PreferredBackend != "" {
					t.Errorf("Download with CDPSession must not synthesize PreferredBackend, got %q", req.PreferredBackend)
				}
				return ports.RouteDecision{
					BackendKind:   ports.BrowserBackendPlaywrightMCP,
					FallbackOrder: []ports.BrowserBackendKind{ports.BrowserBackendPlaywrightMCP, ports.BrowserBackendBoxChromeDP},
					Tier:          ports.BrowserTierStateless,
					Mode:          ports.BrowserRoutingModeAuto,
					MatchedScope:  "default",
				}, nil
			}),
			Backends: map[ports.BrowserBackendKind]ports.BrowserBackend{
				ports.BrowserBackendPlaywrightMCP: dlBackend,
			},
		})
		dlRes, err := svcDL.Download(ctx, extract.Target{
			AccountID:  "acct_acme",
			BotID:      "bot_atlas",
			RunID:      "run_r3_dl_cdp",
			BrowserID:  "br-r3-dl",
			CurrentURL: "https://crm.acme.test/leads",
			CDPSession: &stubCDPRunner{id: "cdp-unsupported-for-dl"},
		}, extract.DownloadRequest{DestPath: "reports/leads.csv"})
		if err != nil {
			t.Fatalf("Download(CDPSession + router/backend available) err = %v", err)
		}
		if dlRes.WorkspacePath != "reports/leads.csv" || dlBackend.openCalls.Load() != 1 {
			t.Fatalf("unexpected Download result=%+v openCalls=%d", dlRes, dlBackend.openCalls.Load())
		}
	})

	// Finding 2: When actionURL is empty/about:blank and planExecutionTarget resolves
	// a blocked/disallowed live routeURL, validate BEFORE calling router.Resolve AND
	// record the actual blocked live URL in audit (both for blocklist and router blocks).
	t.Run("2_LiveRouteURLBlockedBeforeRouterAndAuditsActualBlockedURL", func(t *testing.T) {
		base := openFixtureSession(t, "https://crm.acme.test/leads", crmLeadsPageFixture(), nil)

		// 2a. Sensitive / disallowed live URL with empty or about:blank CurrentURL
		// is blocked BEFORE router.Resolve is invoked and audits the live URL.
		for _, tc := range []struct {
			name       string
			currentURL string
			liveURL    string
			wantTarget string
		}{
			{
				name:       "sensitive_bank_empty_current",
				currentURL: "",
				liveURL:    "https://bank.chase.com/accounts",
				wantTarget: "https://bank.chase.com/accounts",
			},
			{
				name:       "disallowed_file_about_blank_current",
				currentURL: "about:blank",
				liveURL:    "file:///etc/passwd",
				wantTarget: "/etc/passwd",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				aud := actions.NewMemoryAuditRecorder()
				var routerCalls atomic.Int32
				svc := extract.NewService(extract.Config{
					Policy: &stubPolicy{outcome: ports.PolicyOutcomeAllow},
					Audit:  aud,
					Router: stubRouterFunc(func(context.Context, ports.RouteRequest) (ports.RouteDecision, error) {
						routerCalls.Add(1)
						return ports.RouteDecision{BackendKind: ports.BrowserBackendPlaywrightMCP}, nil
					}),
				})
				liveSess := &customIDSession{
					BrowserSession: base,
					id:             "sess-" + tc.name,
					tabsFn: func(context.Context) ([]ports.BrowserTab, error) {
						return []ports.BrowserTab{{ID: "t1", URL: tc.liveURL, Active: true}}, nil
					},
				}
				_, err := svc.Extract(ctx, extract.Target{
					AccountID:      "acct_acme",
					BotID:          "bot_atlas",
					RunID:          "run_r3_2a_" + tc.name,
					CurrentURL:     tc.currentURL,
					BrowserSession: liveSess,
				}, extract.ExtractRequest{Schema: json.RawMessage(`{"lead":"string"}`)})
				if !errors.Is(err, extract.ErrSiteBlocked) {
					t.Fatalf("Extract(%s) err = %v, want ErrSiteBlocked", tc.name, err)
				}
				if routerCalls.Load() != 0 {
					t.Fatalf("%s: router.Resolve called %d times, want 0 (blocked before router)", tc.name, routerCalls.Load())
				}
				entries := aud.Entries()
				if len(entries) == 0 || entries[len(entries)-1].Outcome != "blocked" || !strings.Contains(entries[len(entries)-1].Target, tc.wantTarget) {
					t.Fatalf("%s: expected blocked audit target containing %q, got entries=%+v", tc.name, tc.wantTarget, entries)
				}
			})
		}

		// 2b. Router-blocked live URL (not in built-in sensitive list) with blank CurrentURL
		// records the actual live URL (not empty/about:blank) in the blocked audit entry.
		audRouter := actions.NewMemoryAuditRecorder()
		const routerBlockedURL = "https://router-blocked.acme.test/admin"
		svcRouterBlock := extract.NewService(extract.Config{
			Policy: &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:  audRouter,
			Router: stubRouterFunc(func(_ context.Context, req ports.RouteRequest) (ports.RouteDecision, error) {
				if req.URL == routerBlockedURL {
					return ports.RouteDecision{}, ports.ErrSiteBlocked
				}
				return ports.RouteDecision{BackendKind: ports.BrowserBackendPlaywrightMCP}, nil
			}),
		})
		routerBlockedSess := &customIDSession{
			BrowserSession: base,
			id:             "sess-router-blocked-live",
			tabsFn: func(context.Context) ([]ports.BrowserTab, error) {
				return []ports.BrowserTab{{ID: "t1", URL: routerBlockedURL, Active: true}}, nil
			},
		}
		if _, err := svcRouterBlock.Extract(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_r3_2b",
			CurrentURL:     "about:blank",
			BrowserSession: routerBlockedSess,
		}, extract.ExtractRequest{Schema: json.RawMessage(`{"lead":"string"}`)}); !errors.Is(err, extract.ErrSiteBlocked) {
			t.Fatalf("Extract(router-blocked live URL) err = %v, want ErrSiteBlocked", err)
		}
		entries := audRouter.Entries()
		if len(entries) == 0 || entries[len(entries)-1].Outcome != "blocked" || entries[len(entries)-1].Target != routerBlockedURL {
			t.Fatalf("expected blocked audit target %q, got entries=%+v", routerBlockedURL, entries)
		}
	})
}

// TestBRWExtractBugbotRound4Regressions covers both Round 4 incremental Bugbot
// edge cases in internal/browser/extract/extract.go and files.go.
func TestBRWExtractBugbotRound4Regressions(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct_acme")

	// Finding 1: Explicit Target.RouteDecision (and router decisions with empty
	// Mode / MatchedScope) must NOT reuse an incompatible pre-attached BrowserSession
	// or CDPSession.
	t.Run("1_ExplicitRouteDecisionAndEmptyScopeModeEnforcedOnPreAttachedHandles", func(t *testing.T) {
		base := openFixtureSession(t, "https://crm.acme.test/leads", crmLeadsPageFixture(), nil)
		aud := actions.NewMemoryAuditRecorder()

		// 1a. Explicit Target.RouteDecision{BackendKind: PlaywrightMCP} + incompatible
		// pre-attached BrowserSession (PlaywrightPersistentMCP) routes to PlaywrightMCP.
		pwBackend1 := &stubBackend{
			kind: ports.BrowserBackendPlaywrightMCP,
			openFn: func(context.Context, ports.BrowserOpenRequest) (ports.BrowserSession, error) {
				return &customIDSession{
					BrowserSession: base,
					id:             "pw-explicit-sess",
					kind:           ports.BrowserBackendPlaywrightMCP,
				}, nil
			},
		}
		svc1 := extract.NewService(extract.Config{
			Policy: &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:  aud,
			Backends: map[ports.BrowserBackendKind]ports.BrowserBackend{
				ports.BrowserBackendPlaywrightMCP: pwBackend1,
			},
		})
		persistSess := &customIDSession{
			BrowserSession: base,
			id:             "persist-incompatible",
			kind:           ports.BrowserBackendPlaywrightPersistentMCP,
		}
		res1, err := svc1.Extract(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_r4_1a",
			BrowserID:      "br-r4-1a",
			CurrentURL:     "https://crm.acme.test/leads",
			BrowserSession: persistSess,
			RouteDecision: &ports.RouteDecision{
				BackendKind: ports.BrowserBackendPlaywrightMCP,
			},
		}, extract.ExtractRequest{Schema: json.RawMessage(`{"lead":"string","status":"string","value":"number"}`)})
		if err != nil {
			t.Fatalf("Extract(explicit RouteDecision + incompatible BrowserSession) err = %v", err)
		}
		if res1.BackendKind != ports.BrowserBackendPlaywrightMCP || pwBackend1.openCalls.Load() != 1 {
			t.Fatalf("expected routed PlaywrightMCP (open=1), got kind=%s open=%d", res1.BackendKind, pwBackend1.openCalls.Load())
		}

		// 1b. Explicit Target.RouteDecision{BackendKind: PlaywrightMCP, Mode: auto, MatchedScope: default}
		// + incompatible pre-attached CDPSession routes to PlaywrightMCP (never reuses CDPSession).
		pwBackend2 := &stubBackend{
			kind: ports.BrowserBackendPlaywrightMCP,
			openFn: func(context.Context, ports.BrowserOpenRequest) (ports.BrowserSession, error) {
				return &customIDSession{
					BrowserSession: base,
					id:             "pw-explicit-cdp",
					kind:           ports.BrowserBackendPlaywrightMCP,
				}, nil
			},
		}
		svc2 := extract.NewService(extract.Config{
			Policy: &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:  aud,
			Backends: map[ports.BrowserBackendKind]ports.BrowserBackend{
				ports.BrowserBackendPlaywrightMCP: pwBackend2,
			},
		})
		res2, err := svc2.Extract(ctx, extract.Target{
			AccountID:  "acct_acme",
			BotID:      "bot_atlas",
			RunID:      "run_r4_1b",
			BrowserID:  "br-r4-1b",
			CurrentURL: "https://crm.acme.test/leads",
			CDPSession: &stubCDPRunner{id: "cdp-incompatible"},
			RouteDecision: &ports.RouteDecision{
				BackendKind:  ports.BrowserBackendPlaywrightMCP,
				Mode:         ports.BrowserRoutingModeAuto,
				MatchedScope: "default",
			},
		}, extract.ExtractRequest{Schema: json.RawMessage(`{"lead":"string","status":"string","value":"number"}`)})
		if err != nil {
			t.Fatalf("Extract(explicit RouteDecision + incompatible CDPSession) err = %v", err)
		}
		if res2.BackendKind != ports.BrowserBackendPlaywrightMCP || pwBackend2.openCalls.Load() != 1 {
			t.Fatalf("expected routed PlaywrightMCP (open=1), got kind=%s open=%d", res2.BackendKind, pwBackend2.openCalls.Load())
		}

		// 1c. Router returning RouteDecision with empty Mode / MatchedScope directing
		// to PlaywrightMCP must NOT reuse an incompatible pre-attached BrowserbaseMCP session.
		pwBackend3 := &stubBackend{
			kind: ports.BrowserBackendPlaywrightMCP,
			openFn: func(context.Context, ports.BrowserOpenRequest) (ports.BrowserSession, error) {
				return &customIDSession{
					BrowserSession: base,
					id:             "pw-empty-scope",
					kind:           ports.BrowserBackendPlaywrightMCP,
				}, nil
			},
		}
		svc3 := extract.NewService(extract.Config{
			Policy: &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:  aud,
			Router: stubRouterFunc(func(context.Context, ports.RouteRequest) (ports.RouteDecision, error) {
				return ports.RouteDecision{
					BackendKind: ports.BrowserBackendPlaywrightMCP,
				}, nil
			}),
			Backends: map[ports.BrowserBackendKind]ports.BrowserBackend{
				ports.BrowserBackendPlaywrightMCP: pwBackend3,
			},
		})
		bbSess := &customIDSession{
			BrowserSession: base,
			id:             "bb-incompatible",
			kind:           ports.BrowserBackendBrowserbaseMCP,
		}
		res3, err := svc3.Extract(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_r4_1c",
			BrowserID:      "br-r4-1c",
			CurrentURL:     "https://crm.acme.test/leads",
			BrowserSession: bbSess,
		}, extract.ExtractRequest{Schema: json.RawMessage(`{"lead":"string","status":"string","value":"number"}`)})
		if err != nil {
			t.Fatalf("Extract(empty Mode/MatchedScope router + incompatible BrowserbaseMCP) err = %v", err)
		}
		if res3.BackendKind != ports.BrowserBackendPlaywrightMCP || pwBackend3.openCalls.Load() != 1 {
			t.Fatalf("expected routed PlaywrightMCP (open=1), got kind=%s open=%d", res3.BackendKind, pwBackend3.openCalls.Load())
		}
	})

	// Finding 2: Tabs preserves explicit about:blank destination on new/switch even
	// when the previous active tab is restricted, AND allows list/close cleanup when
	// CurrentURL is omitted and the active tab is on a blocked URL.
	t.Run("2_TabsPreservesExplicitAboutBlankAndAllowsBlockedTabCleanup", func(t *testing.T) {
		// 2a. Tabs(new, URL="about:blank") and Tabs(switch -> about:blank tab) while
		// previous active tab is restricted.acme.test (policy-denied) must evaluate
		// policy against about:blank, not the previous restricted tab.
		polRestricted := &siteAwarePolicy{
			denySites: map[string]bool{"restricted.acme.test": true},
		}
		audRestricted := actions.NewMemoryAuditRecorder()
		ftsBlank := newFakeBrowserTabSession(t, "https://restricted.acme.test/admin", []ports.BrowserTab{
			{ID: "tab-restricted", URL: "https://restricted.acme.test/admin", Title: "Admin", Active: true},
			{ID: "tab-blank", URL: "about:blank", Title: "Blank", Active: false},
		})
		svcRestricted := extract.NewService(extract.Config{
			Policy: polRestricted,
			Audit:  audRestricted,
			Router: browserfake.NewRouter(nil, nil),
		})
		resNewBlank, err := svcRestricted.Tabs(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_r4_2a_new",
			CurrentURL:     "",
			BrowserSession: ftsBlank,
		}, extract.TabsRequest{Action: "new", URL: "about:blank"})
		if err != nil {
			t.Fatalf("Tabs(new about:blank while active tab restricted) err = %v", err)
		}
		if resNewBlank.ActiveTabID == "" {
			t.Fatalf("expected newly opened about:blank tab active ID, got %+v", resNewBlank)
		}

		// Reset active tab back to restricted and test switch -> about:blank tab.
		ftsSwitchBlank := newFakeBrowserTabSession(t, "https://restricted.acme.test/admin", []ports.BrowserTab{
			{ID: "tab-restricted", URL: "https://restricted.acme.test/admin", Title: "Admin", Active: true},
			{ID: "tab-blank", URL: "about:blank", Title: "Blank", Active: false},
		})
		resSwBlank, err := svcRestricted.Tabs(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_r4_2a_switch",
			CurrentURL:     "",
			BrowserSession: ftsSwitchBlank,
		}, extract.TabsRequest{Action: "switch", TabID: "tab-blank"})
		if err != nil {
			t.Fatalf("Tabs(switch -> about:blank while active tab restricted) err = %v", err)
		}
		if resSwBlank.ActiveTabID != "tab-blank" {
			t.Fatalf("ActiveTabID = %q, want tab-blank", resSwBlank.ActiveTabID)
		}
		for _, entry := range audRestricted.Entries() {
			if entry.Target != "about:blank" {
				t.Fatalf("audit entry target = %q, want about:blank (must not evaluate previous restricted tab)", entry.Target)
			}
		}

		// 2b. Tabs(list) and Tabs(close) when CurrentURL == "" and active tab is on a
		// blocked banking URL must succeed (list filters blocked tab; close removes it).
		ftsBlocked := newFakeBrowserTabSession(t, "https://crm.acme.test/leads", []ports.BrowserTab{
			{ID: "tab-bank", URL: "https://bank.chase.com/accounts", Title: "Chase", Active: true},
			{ID: "tab-crm", URL: "https://crm.acme.test/leads", Title: "CRM", Active: false},
		})
		svcBlocked := extract.NewService(extract.Config{
			Policy: &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:  actions.NewMemoryAuditRecorder(),
			Router: browserfake.NewRouter(nil, nil),
		})
		listRes, err := svcBlocked.Tabs(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_r4_2b_list",
			CurrentURL:     "",
			BrowserSession: ftsBlocked,
		}, extract.TabsRequest{Action: "list"})
		if err != nil {
			t.Fatalf("Tabs(list with active blocked tab & empty CurrentURL) err = %v", err)
		}
		if len(listRes.Tabs) != 1 || listRes.Tabs[0].ID != "tab-crm" {
			t.Fatalf("Tabs(list) = %+v, want only tab-crm (blocked tab filtered)", listRes.Tabs)
		}

		closeRes, err := svcBlocked.Tabs(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_r4_2b_close",
			CurrentURL:     "",
			BrowserSession: ftsBlocked,
		}, extract.TabsRequest{Action: "close", TabID: "tab-bank"})
		if err != nil {
			t.Fatalf("Tabs(close active blocked tab & empty CurrentURL) err = %v", err)
		}
		if len(closeRes.Tabs) != 1 || closeRes.Tabs[0].ID != "tab-crm" {
			t.Fatalf("Tabs(close) remaining = %+v, want [tab-crm]", closeRes.Tabs)
		}

		// 2c. Tabs(list) and Tabs(close) when active tab is blocked by router.Resolve
		// (custom per-bot site block) also succeed so blocked tabs can be filtered & closed.
		ftsRtrBlocked := newFakeBrowserTabSession(t, "https://router-blocked.acme.test/panel", []ports.BrowserTab{
			{ID: "tab-rtr-blocked", URL: "https://router-blocked.acme.test/panel", Title: "Panel", Active: true},
			{ID: "tab-crm", URL: "https://crm.acme.test/leads", Title: "CRM", Active: false},
		})
		svcRtrBlocked := extract.NewService(extract.Config{
			Policy: &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:  actions.NewMemoryAuditRecorder(),
			Router: stubRouterFunc(func(_ context.Context, req ports.RouteRequest) (ports.RouteDecision, error) {
				if strings.Contains(req.URL, "router-blocked.acme.test") {
					return ports.RouteDecision{}, ports.ErrSiteBlocked
				}
				return ports.RouteDecision{BackendKind: ports.BrowserBackendPlaywrightMCP, Mode: ports.BrowserRoutingModeAuto, MatchedScope: "default"}, nil
			}),
		})
		if _, err := svcRtrBlocked.Tabs(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_r4_2c_list",
			CurrentURL:     "",
			BrowserSession: ftsRtrBlocked,
		}, extract.TabsRequest{Action: "list"}); err != nil {
			t.Fatalf("Tabs(list with active router-blocked tab) err = %v", err)
		}
		if closeRtr, err := svcRtrBlocked.Tabs(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_r4_2c_close",
			CurrentURL:     "",
			BrowserSession: ftsRtrBlocked,
		}, extract.TabsRequest{Action: "close", TabID: "tab-rtr-blocked"}); err != nil || len(closeRtr.Tabs) != 1 || closeRtr.Tabs[0].ID != "tab-crm" {
			t.Fatalf("Tabs(close active router-blocked tab) = (%+v, %v), want [tab-crm]", closeRtr.Tabs, err)
		}
	})

	// Round 5 tight scoping & fail-closed guarantees on preserveAboutBlank and
	// allowBlockedLiveTab.
	t.Run("3_Round5TightScopingAndFailClosedRouting", func(t *testing.T) {
		// 3a. CurrentURL == "about:blank" with omitted req.URL (new) or missing
		// switch destination MUST NOT enable preserveAboutBlank.
		polRestricted := &siteAwarePolicy{
			denySites: map[string]bool{"restricted.acme.test": true},
		}
		ftsRestricted := newFakeBrowserTabSession(t, "https://restricted.acme.test/admin", []ports.BrowserTab{
			{ID: "tab-restricted", URL: "https://restricted.acme.test/admin", Title: "Admin", Active: true},
		})
		svcRestricted := extract.NewService(extract.Config{
			Policy: polRestricted,
			Audit:  actions.NewMemoryAuditRecorder(),
			Router: browserfake.NewRouter(nil, nil),
		})
		if _, err := svcRestricted.Tabs(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_r5_3a_new",
			CurrentURL:     "about:blank",
			BrowserSession: ftsRestricted,
		}, extract.TabsRequest{Action: "new", URL: ""}); !errors.Is(err, extract.ErrPolicyDenied) {
			t.Fatalf("Tabs(new URL=\"\", CurrentURL=\"about:blank\" on restricted tab) err = %v, want ErrPolicyDenied", err)
		}
		if _, err := svcRestricted.Tabs(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_r5_3a_switch",
			CurrentURL:     "about:blank",
			BrowserSession: ftsRestricted,
		}, extract.TabsRequest{Action: "switch", TabID: "tab-missing"}); !errors.Is(err, extract.ErrPolicyDenied) {
			t.Fatalf("Tabs(switch missing tab, CurrentURL=\"about:blank\" on restricted tab) err = %v, want ErrPolicyDenied", err)
		}

		// 3b. preserveAboutBlank keeps routing active via s.router.Resolve:
		// (i) !hasExisting opens a new backend session cleanly (no ErrInvalidInput),
		// (ii) host offline + local_only fails closed with ErrHostOfflineLocalOnly,
		// (iii) incompatible pre-attached session is NOT reused,
		// (iv) blocked live active tab fails closed with ErrSiteBlocked.
		pwNewBackend := &stubBackend{
			kind: ports.BrowserBackendPlaywrightMCP,
			openFn: func(context.Context, ports.BrowserOpenRequest) (ports.BrowserSession, error) {
				return newFakeBrowserTabSession(t, "https://crm.acme.test/leads", []ports.BrowserTab{
					{ID: "t1", URL: "about:blank", Title: "Blank", Active: true},
				}), nil
			},
		}
		svcFreshBlank := extract.NewService(extract.Config{
			Policy: &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:  actions.NewMemoryAuditRecorder(),
			Router: browserfake.NewRouter(nil, nil),
			Backends: map[ports.BrowserBackendKind]ports.BrowserBackend{
				ports.BrowserBackendPlaywrightMCP: pwNewBackend,
			},
		})
		if _, err := svcFreshBlank.Tabs(ctx, extract.Target{
			AccountID: "acct_acme",
			BotID:     "bot_atlas",
			RunID:     "run_r5_3b_fresh",
			BrowserID: "br-r5-fresh",
		}, extract.TabsRequest{Action: "new", URL: "about:blank"}); err != nil {
			t.Fatalf("Tabs(new about:blank without existing session) err = %v, want nil", err)
		}
		if pwNewBackend.openCalls.Load() != 1 {
			t.Fatalf("expected 1 backend Open call on fresh about:blank tab, got %d", pwNewBackend.openCalls.Load())
		}

		localOnlyRepo := browserfake.NewRoutingRepo()
		if err := localOnlyRepo.PutOrgPolicy(ctx, ports.BrowserRoutingPolicy{
			ID:              "org-local-only",
			Mode:            ports.BrowserRoutingModeLocalOnly,
			OfflineFallback: ports.BrowserOfflineFailHostOffline,
		}, 0); err != nil {
			t.Fatalf("PutOrgPolicy(local_only): %v", err)
		}
		hostOffline := false
		svcOffline := extract.NewService(extract.Config{
			Policy: &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:  actions.NewMemoryAuditRecorder(),
			Router: browserfake.NewRouter(localOnlyRepo, nil),
		})
		if _, err := svcOffline.Tabs(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_r5_3b_offline",
			HostOnline:     &hostOffline,
			BrowserSession: ftsRestricted,
		}, extract.TabsRequest{Action: "new", URL: "about:blank"}); !errors.Is(err, ports.ErrHostOfflineLocalOnly) {
			t.Fatalf("Tabs(new about:blank while host offline local_only) err = %v, want ErrHostOfflineLocalOnly", err)
		}

		stealthRepo := browserfake.NewRoutingRepo()
		if err := stealthRepo.PutOrgPolicy(ctx, ports.BrowserRoutingPolicy{
			ID:              "org-stealth",
			Mode:            ports.BrowserRoutingModeCloudStealth,
			OfflineFallback: ports.BrowserOfflineQueueAndNotify,
		}, 0); err != nil {
			t.Fatalf("PutOrgPolicy(cloud_stealth): %v", err)
		}
		bbBackend := &stubBackend{
			kind: ports.BrowserBackendBrowserbaseMCP,
			openFn: func(context.Context, ports.BrowserOpenRequest) (ports.BrowserSession, error) {
				return newFakeBrowserTabSession(t, "https://crm.acme.test/leads", []ports.BrowserTab{
					{ID: "t-bb", URL: "about:blank", Title: "Blank", Active: true},
				}), nil
			},
		}
		svcStealth := extract.NewService(extract.Config{
			Policy: &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:  actions.NewMemoryAuditRecorder(),
			Router: browserfake.NewRouter(stealthRepo, nil),
			Backends: map[ports.BrowserBackendKind]ports.BrowserBackend{
				ports.BrowserBackendBrowserbaseMCP: bbBackend,
			},
		})
		incompatPersist := &customIDSession{
			BrowserSession: ftsRestricted,
			id:             "persist-r5-incompat",
			kind:           ports.BrowserBackendPlaywrightPersistentMCP,
		}
		if _, err := svcStealth.Tabs(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_r5_3b_incompat",
			BrowserID:      "br-r5-incompat",
			BrowserSession: incompatPersist,
		}, extract.TabsRequest{Action: "new", URL: "about:blank"}); err != nil {
			t.Fatalf("Tabs(new about:blank with incompatible pre-attached session) err = %v", err)
		}
		if bbBackend.openCalls.Load() != 1 {
			t.Fatalf("expected BrowserbaseMCP open=1 instead of reusing incompatible persistent session, got %d", bbBackend.openCalls.Load())
		}

		ftsBankActive := newFakeBrowserTabSession(t, "https://crm.acme.test/leads", []ports.BrowserTab{
			{ID: "tab-bank", URL: "https://bank.chase.com/accounts", Title: "Chase", Active: true},
			{ID: "tab-crm", URL: "https://crm.acme.test/leads", Title: "CRM", Active: false},
			{ID: "tab-blank", URL: "about:blank", Title: "Blank", Active: false},
		})
		svcDefault := extract.NewService(extract.Config{
			Policy: &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:  actions.NewMemoryAuditRecorder(),
			Router: browserfake.NewRouter(nil, nil),
		})
		if _, err := svcDefault.Tabs(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_r5_3b_blocked_active",
			BrowserSession: ftsBankActive,
		}, extract.TabsRequest{Action: "new", URL: "about:blank"}); !errors.Is(err, extract.ErrSiteBlocked) {
			t.Fatalf("Tabs(new about:blank while active tab is blocked bank) err = %v, want ErrSiteBlocked", err)
		}

		// 3c. allowBlockedLiveTab scoping:
		// (i) !hasExistingBrowserSession MUST NOT suppress a blocked URL from actions.CachedURL.
		actSvc := actions.NewService(actions.Config{
			Policy: &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:  actions.NewMemoryAuditRecorder(),
		})
		actSvc.RecordSnapshot("br-r5-stale", snapshot.Snapshot{URL: "https://bank.chase.com/accounts", Title: "Chase"})
		svcWithActions := extract.NewService(extract.Config{
			Actions: actSvc,
			Policy:  polRestricted,
			Audit:   actions.NewMemoryAuditRecorder(),
			Router:  browserfake.NewRouter(nil, nil),
		})
		if _, err := svcWithActions.Tabs(ctx, extract.Target{
			AccountID: "acct_acme",
			BotID:     "bot_atlas",
			RunID:     "run_r5_3c_no_existing",
			BrowserID: "br-r5-stale",
		}, extract.TabsRequest{Action: "list"}); !errors.Is(err, extract.ErrSiteBlocked) {
			t.Fatalf("Tabs(list without existing BrowserSession + stale blocked CachedURL) err = %v, want ErrSiteBlocked", err)
		}

		// (ii) Existing BrowserSession on a non-blocked tab (restricted.acme.test)
		// MUST NOT have its live tab URL erased by a stale blocked actions.CachedURL.
		if _, err := svcWithActions.Tabs(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_r5_3c_stale_cache_does_not_erase",
			BrowserID:      "br-r5-stale",
			BrowserSession: ftsRestricted,
		}, extract.TabsRequest{Action: "list"}); !errors.Is(err, extract.ErrPolicyDenied) {
			t.Fatalf("Tabs(list on restricted BrowserSession + stale blocked CachedURL) err = %v, want ErrPolicyDenied (live tab URL must not be erased)", err)
		}

		// (iii) Closing an UNBLOCKED tab (tab-crm or tab-blank) while active tab is
		// blocked MUST fail closed with ErrSiteBlocked.
		for _, unblockedID := range []string{"tab-crm", "tab-blank"} {
			if _, err := svcDefault.Tabs(ctx, extract.Target{
				AccountID:      "acct_acme",
				BotID:          "bot_atlas",
				RunID:          "run_r5_3c_close_" + unblockedID,
				BrowserSession: ftsBankActive,
			}, extract.TabsRequest{Action: "close", TabID: unblockedID}); !errors.Is(err, extract.ErrSiteBlocked) {
				t.Fatalf("Tabs(close unblocked %s while active tab is blocked) err = %v, want ErrSiteBlocked", unblockedID, err)
			}
		}

		// (iv) Tabs(list) and Tabs(close blocked tab) STILL run s.router.Resolve on
		// about:blank so ErrHostOfflineLocalOnly and preAttachedSessionAllowed apply.
		if _, err := svcOffline.Tabs(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_r5_3c_list_offline",
			HostOnline:     &hostOffline,
			BrowserSession: ftsBankActive,
		}, extract.TabsRequest{Action: "list"}); !errors.Is(err, ports.ErrHostOfflineLocalOnly) {
			t.Fatalf("Tabs(list on blocked tab while host offline local_only) err = %v, want ErrHostOfflineLocalOnly", err)
		}
		if _, err := svcOffline.Tabs(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_r5_3c_close_offline",
			HostOnline:     &hostOffline,
			BrowserSession: ftsBankActive,
		}, extract.TabsRequest{Action: "close", TabID: "tab-bank"}); !errors.Is(err, ports.ErrHostOfflineLocalOnly) {
			t.Fatalf("Tabs(close blocked tab while host offline local_only) err = %v, want ErrHostOfflineLocalOnly", err)
		}

		bbListBackend := &stubBackend{
			kind: ports.BrowserBackendBrowserbaseMCP,
			openFn: func(context.Context, ports.BrowserOpenRequest) (ports.BrowserSession, error) {
				return newFakeBrowserTabSession(t, "https://crm.acme.test/leads", []ports.BrowserTab{
					{ID: "t-bb-safe", URL: "https://crm.acme.test/leads", Title: "CRM", Active: true},
				}), nil
			},
		}
		svcStealthList := extract.NewService(extract.Config{
			Policy: &stubPolicy{outcome: ports.PolicyOutcomeAllow},
			Audit:  actions.NewMemoryAuditRecorder(),
			Router: browserfake.NewRouter(stealthRepo, nil),
			Backends: map[ports.BrowserBackendKind]ports.BrowserBackend{
				ports.BrowserBackendBrowserbaseMCP: bbListBackend,
			},
		})
		incompatBlockedPersist := &customIDSession{
			BrowserSession: ftsBankActive,
			id:             "persist-r5-blocked",
			kind:           ports.BrowserBackendPlaywrightPersistentMCP,
		}
		if _, err := svcStealthList.Tabs(ctx, extract.Target{
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			RunID:          "run_r5_3c_list_incompat",
			BrowserID:      "br-r5-list-incompat",
			BrowserSession: incompatBlockedPersist,
		}, extract.TabsRequest{Action: "list"}); err != nil {
			t.Fatalf("Tabs(list on blocked tab with incompatible pre-attached session) err = %v", err)
		}
		if bbListBackend.openCalls.Load() != 1 {
			t.Fatalf("expected BrowserbaseMCP open=1 on blocked-tab list instead of reusing incompatible persistent session, got %d", bbListBackend.openCalls.Load())
		}
	})
}

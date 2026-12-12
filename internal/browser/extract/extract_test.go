package extract_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/cdproto/target"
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

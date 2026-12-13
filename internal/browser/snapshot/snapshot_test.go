package snapshot_test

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
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/accessibility"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/dom"
	"github.com/chromedp/chromedp"
	"github.com/coder/websocket"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo-fakes/browsermcp"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/box/chrome"
	"github.com/hugo-ai/hugo/internal/browser/session"
	"github.com/hugo-ai/hugo/internal/browser/snapshot"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	browserfake "github.com/hugo-ai/hugo/pkg/ports/browser/fake"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

// syncBuffer is a concurrency-safe bytes.Buffer for capturing structured logs.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// axStr constructs an accessibility.Value holding a JSON string.
func axStr(t accessibility.ValueType, s string) *accessibility.Value {
	raw, _ := json.Marshal(s)
	return &accessibility.Value{Type: t, Value: raw}
}

// axBool constructs an accessibility.Value holding a JSON boolean.
func axBool(t accessibility.ValueType, v bool) *accessibility.Value {
	raw, _ := json.Marshal(v)
	return &accessibility.Value{Type: t, Value: raw}
}

// axInt constructs an accessibility.Value holding a JSON integer.
func axInt(t accessibility.ValueType, v int) *accessibility.Value {
	raw, _ := json.Marshal(v)
	return &accessibility.Value{Type: t, Value: raw}
}

// fixtureCRMLeads returns the 25 deterministic CRM leads for AC-1 golden tests.
var fixtureCRMLeads = []string{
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

// mockCDPPageState serves deterministic CDP WebSocket responses compatible
// with chromedp v0.24.8 + internal/browser/session.Manager.
type mockCDPPageState struct {
	mu              sync.RWMutex
	title           string
	url             string
	mainFrameID     cdp.FrameID
	childFrames     []*cdp.Frame
	axByFrame       map[cdp.FrameID][]*accessibility.Node
	domByBackendID  map[cdp.BackendNodeID]*cdp.Node
	screenshotPNG   []byte
	screenshotCalls int
}

type mockCDPServer struct {
	state *mockCDPPageState
	srv   *httptest.Server
	wsURL string
}

func newMockCDPServer(t *testing.T, state *mockCDPPageState) *mockCDPServer {
	t.Helper()
	m := &mockCDPServer{state: state}
	mux := http.NewServeMux()
	mux.HandleFunc("/devtools/browser/test-token", m.handleWS)
	m.srv = httptest.NewServer(mux)
	m.wsURL = "ws://" + strings.TrimPrefix(m.srv.URL, "http://") + "/devtools/browser/test-token"
	t.Cleanup(m.srv.Close)
	return m
}

func (m *mockCDPServer) handleWS(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer func() { _ = c.Close(websocket.StatusNormalClosure, "") }()

	ctx := r.Context()
	const targetID = "target-page-1"
	const sessID = "cdp-session-1"

	for {
		_, data, err := c.Read(ctx)
		if err != nil {
			return
		}
		var req struct {
			ID        int64           `json:"id"`
			SessionID string          `json:"sessionId,omitempty"`
			Method    string          `json:"method"`
			Params    json.RawMessage `json:"params,omitempty"`
		}
		if err := json.Unmarshal(data, &req); err != nil {
			continue
		}

		writeMsg := func(v any) error {
			raw, _ := json.Marshal(v)
			return c.Write(ctx, websocket.MessageText, raw)
		}
		reply := func(res any) {
			_ = writeMsg(map[string]any{
				"id":        req.ID,
				"sessionId": req.SessionID,
				"result":    res,
			})
		}

		switch req.Method {
		case "Browser.getVersion":
			reply(map[string]any{
				"protocolVersion": "1.3",
				"product":         "HeadlessChrome/Mock",
			})
		case "Target.setDiscoverTargets":
			reply(map[string]any{})
		case "Target.getTargets":
			m.state.mu.RLock()
			urlStr := m.state.url
			titleStr := m.state.title
			m.state.mu.RUnlock()
			reply(map[string]any{
				"targetInfos": []map[string]any{{
					"targetId": targetID,
					"type":     "page",
					"title":    titleStr,
					"url":      urlStr,
					"attached": false,
				}},
			})
		case "Target.createTarget":
			reply(map[string]any{"targetId": targetID})
		case "Target.attachToTarget":
			m.state.mu.RLock()
			urlStr := m.state.url
			titleStr := m.state.title
			m.state.mu.RUnlock()
			_ = writeMsg(map[string]any{
				"method": "Target.attachedToTarget",
				"params": map[string]any{
					"sessionId": sessID,
					"targetInfo": map[string]any{
						"targetId": targetID,
						"type":     "page",
						"title":    titleStr,
						"url":      urlStr,
						"attached": true,
					},
					"waitingForDebugger": false,
				},
			})
			reply(map[string]any{"sessionId": sessID})
		case "Target.detachFromTarget":
			reply(map[string]any{})
		case "Target.activateTarget":
			reply(map[string]any{})
		case "Page.enable", "Runtime.enable", "DOM.enable", "Accessibility.enable", "Log.enable":
			reply(map[string]any{})
		case "Page.getFrameTree":
			m.state.mu.RLock()
			mainID := m.state.mainFrameID
			if mainID == "" {
				mainID = "frame-main"
			}
			childTrees := make([]map[string]any, 0, len(m.state.childFrames))
			for _, cf := range m.state.childFrames {
				childTrees = append(childTrees, map[string]any{
					"frame": map[string]any{
						"id":       cf.ID,
						"parentId": cf.ParentID,
						"name":     cf.Name,
						"url":      cf.URL,
					},
				})
			}
			ft := map[string]any{
				"frameTree": map[string]any{
					"frame": map[string]any{
						"id":   mainID,
						"name": m.state.title,
						"url":  m.state.url,
					},
					"childFrames": childTrees,
				},
			}
			m.state.mu.RUnlock()
			reply(ft)
		case "Accessibility.getFullAXTree":
			var params accessibility.GetFullAXTreeParams
			_ = json.Unmarshal(req.Params, &params)
			m.state.mu.RLock()
			fid := params.FrameID
			if fid == "" {
				fid = m.state.mainFrameID
				if fid == "" {
					fid = "frame-main"
				}
			}
			nodes := m.state.axByFrame[fid]
			m.state.mu.RUnlock()
			reply(accessibility.GetFullAXTreeResult{Nodes: nodes})
		case "DOM.describeNode":
			var params dom.DescribeNodeParams
			_ = json.Unmarshal(req.Params, &params)
			m.state.mu.RLock()
			node := m.state.domByBackendID[params.BackendNodeID]
			m.state.mu.RUnlock()
			if node == nil {
				_ = writeMsg(map[string]any{
					"id":        req.ID,
					"sessionId": req.SessionID,
					"error":     map[string]any{"code": -32000, "message": "No node with given backend id"},
				})
			} else {
				reply(dom.DescribeNodeResult{Node: node})
			}
		case "Runtime.evaluate":
			m.state.mu.RLock()
			valRaw, _ := json.Marshal(map[string]string{
				"title": m.state.title,
				"url":   m.state.url,
			})
			m.state.mu.RUnlock()
			reply(map[string]any{
				"result": map[string]any{
					"type":  "object",
					"value": json.RawMessage(valRaw),
				},
			})
		case "Page.captureScreenshot":
			m.state.mu.Lock()
			m.state.screenshotCalls++
			pngBytes := m.state.screenshotPNG
			m.state.mu.Unlock()
			reply(map[string]any{
				"data": base64.StdEncoding.EncodeToString(pngBytes),
			})
		default:
			reply(map[string]any{})
		}
	}
}

type fakeBoxBrowser struct {
	wsURL      string
	profileDir string
}

func (f *fakeBoxBrowser) Ensure(_ context.Context, req ports.BrowserEnsureRequest) (*ports.BrowserSessionInfo, error) {
	return &ports.BrowserSessionInfo{
		BotID:       req.BotID,
		CDPEndpoint: f.wsURL,
		ProfileDir:  f.profileDir,
		PID:         4242,
		Alive:       true,
	}, nil
}

func (f *fakeBoxBrowser) Restart(_ context.Context, req ports.BrowserRestartRequest) (*ports.BrowserRestartResult, error) {
	info, _ := f.Ensure(context.Background(), ports.BrowserEnsureRequest{BotID: req.BotID})
	return &ports.BrowserRestartResult{Session: *info, Restarted: true}, nil
}

func (f *fakeBoxBrowser) Status(_ context.Context, req ports.BrowserStatusRequest) (*ports.BrowserSessionInfo, error) {
	return f.Ensure(context.Background(), ports.BrowserEnsureRequest{BotID: req.BotID})
}

func openMockCDPSession(t *testing.T, state *mockCDPPageState) (*session.Session, *mockCDPServer) {
	t.Helper()
	srv := newMockCDPServer(t, state)
	box := &fakeBoxBrowser{wsURL: srv.wsURL, profileDir: t.TempDir()}
	mgr, err := session.NewManager(session.Config{
		BoxDialer: session.BoxDialerFromBrowser(box),
	})
	if err != nil {
		t.Fatalf("session.NewManager: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })

	ctx, cancel := context.WithTimeout(ports.WithAccount(context.Background(), "acme"), 10*time.Second)
	t.Cleanup(cancel)

	sess, err := mgr.Open(ctx, session.OpenRequest{
		AccountID:  "acme",
		BotID:      "atlas",
		RunID:      "run-snap-1",
		ComputerID: "comp-1",
		Headless:   true,
	})
	if err != nil {
		t.Fatalf("session.Manager.Open: %v", err)
	}
	t.Cleanup(func() { _ = sess.Close() })
	return sess, srv
}

func buildFixtureCRMAXState(includeBanner bool, removeExport bool) *mockCDPPageState {
	const mainFrame cdp.FrameID = "frame-main"
	const billingFrame cdp.FrameID = "frame-billing"

	rowIDs := make([]accessibility.NodeID, 0, len(fixtureCRMLeads))
	rowNodes := make([]*accessibility.Node, 0, len(fixtureCRMLeads))
	for i, lead := range fixtureCRMLeads {
		nid := accessibility.NodeID(fmt.Sprintf("row-%02d", i+1))
		rowIDs = append(rowIDs, nid)
		rowNodes = append(rowNodes, &accessibility.Node{
			NodeID:           nid,
			Role:             axStr(accessibility.ValueTypeRole, "row"),
			Name:             axStr(accessibility.ValueTypeComputedString, lead),
			BackendDOMNodeID: cdp.BackendNodeID(201 + i),
		})
	}

	mainChildren := []accessibility.NodeID{"h1", "filter-input"}
	if includeBanner {
		mainChildren = append([]accessibility.NodeID{"banner-notice"}, mainChildren...)
	}
	if !removeExport {
		mainChildren = append(mainChildren, "export-btn")
	}
	mainChildren = append(mainChildren, "leads-table", "billing-iframe")

	mainNodes := []*accessibility.Node{
		{
			NodeID:   "root",
			Role:     axStr(accessibility.ValueTypeRole, "RootWebArea"),
			Name:     axStr(accessibility.ValueTypeComputedString, "Acme CRM — Leads (25)"),
			ChildIDs: []accessibility.NodeID{"nav", "ignored-wrapper"},
			Properties: []*accessibility.Property{
				{Name: "url", Value: axStr(accessibility.ValueTypeString, "https://hugo.localtest.me/fake/sites/crm")},
			},
		},
		{
			NodeID:           "nav",
			Role:             axStr(accessibility.ValueTypeRole, "navigation"),
			Name:             axStr(accessibility.ValueTypeComputedString, "Main"),
			BackendDOMNodeID: 100,
			ChildIDs:         []accessibility.NodeID{"link-leads", "link-deals"},
		},
		{
			NodeID:           "link-leads",
			Role:             axStr(accessibility.ValueTypeRole, "link"),
			Name:             axStr(accessibility.ValueTypeComputedString, "Leads"),
			BackendDOMNodeID: 101,
			ChildIDs:         []accessibility.NodeID{"link-leads-text"},
			Properties: []*accessibility.Property{
				{Name: "current", Value: axStr(accessibility.ValueTypeToken, "page")},
			},
		},
		{
			NodeID: "link-leads-text",
			Role:   axStr(accessibility.ValueTypeRole, "StaticText"),
			Name:   axStr(accessibility.ValueTypeComputedString, "Leads"),
		},
		{
			NodeID:           "link-deals",
			Role:             axStr(accessibility.ValueTypeRole, "link"),
			Name:             axStr(accessibility.ValueTypeComputedString, "Deals"),
			BackendDOMNodeID: 102,
		},
		{
			// Ignored wrapper should be hoisted seamlessly.
			NodeID:   "ignored-wrapper",
			Ignored:  true,
			Role:     axStr(accessibility.ValueTypeRole, "GenericContainer"),
			ChildIDs: []accessibility.NodeID{"main"},
		},
		{
			NodeID:           "main",
			Role:             axStr(accessibility.ValueTypeRole, "main"),
			BackendDOMNodeID: 110,
			ChildIDs:         mainChildren,
		},
		{
			NodeID:           "h1",
			Role:             axStr(accessibility.ValueTypeRole, "heading"),
			Name:             axStr(accessibility.ValueTypeComputedString, "CRM Leads (25 active)"),
			BackendDOMNodeID: 111,
			Properties: []*accessibility.Property{
				{Name: accessibility.PropertyNameLevel, Value: axInt(accessibility.ValueTypeInteger, 1)},
			},
		},
		{
			NodeID:           "filter-input",
			Role:             axStr(accessibility.ValueTypeRole, "textbox"),
			Name:             axStr(accessibility.ValueTypeComputedString, "Filter leads"),
			Value:            axStr(accessibility.ValueTypeString, ""),
			BackendDOMNodeID: 112,
		},
		{
			NodeID:           "leads-table",
			Role:             axStr(accessibility.ValueTypeRole, "table"),
			Name:             axStr(accessibility.ValueTypeComputedString, "Leads Table"),
			BackendDOMNodeID: 120,
			ChildIDs:         rowIDs,
		},
		{
			NodeID:           "billing-iframe",
			Role:             axStr(accessibility.ValueTypeRole, "Iframe"),
			Name:             axStr(accessibility.ValueTypeComputedString, "Billing Preview"),
			BackendDOMNodeID: 300,
			FrameID:          billingFrame,
		},
	}
	if includeBanner {
		mainNodes = append(mainNodes, &accessibility.Node{
			NodeID:           "banner-notice",
			Role:             axStr(accessibility.ValueTypeRole, "status"),
			Name:             axStr(accessibility.ValueTypeComputedString, "Synced 25 leads"),
			BackendDOMNodeID: 999,
		})
	}
	if !removeExport {
		mainNodes = append(mainNodes,
			&accessibility.Node{
				NodeID:           "export-btn",
				Role:             axStr(accessibility.ValueTypeRole, "button"),
				Name:             axStr(accessibility.ValueTypeComputedString, "Export CSV"),
				BackendDOMNodeID: 113,
				ChildIDs:         []accessibility.NodeID{"export-btn-text"},
			},
			&accessibility.Node{
				NodeID: "export-btn-text",
				Role:   axStr(accessibility.ValueTypeRole, "StaticText"),
				Name:   axStr(accessibility.ValueTypeComputedString, "Export CSV"),
			},
		)
	}
	mainNodes = append(mainNodes, rowNodes...)

	billingNodes := []*accessibility.Node{
		{
			NodeID:   "iframe-root",
			Role:     axStr(accessibility.ValueTypeRole, "RootWebArea"),
			Name:     axStr(accessibility.ValueTypeComputedString, "Billing Preview"),
			ChildIDs: []accessibility.NodeID{"iframe-h2", "iframe-btn"},
		},
		{
			NodeID:           "iframe-h2",
			Role:             axStr(accessibility.ValueTypeRole, "heading"),
			Name:             axStr(accessibility.ValueTypeComputedString, "Invoice Summary"),
			BackendDOMNodeID: 401,
			Properties: []*accessibility.Property{
				{Name: accessibility.PropertyNameLevel, Value: axInt(accessibility.ValueTypeInteger, 2)},
			},
		},
		{
			NodeID:           "iframe-btn",
			Role:             axStr(accessibility.ValueTypeRole, "button"),
			Name:             axStr(accessibility.ValueTypeComputedString, "Download Receipt"),
			BackendDOMNodeID: 402,
		},
	}

	return &mockCDPPageState{
		title:       "Acme CRM — Leads (25)",
		url:         "https://hugo.localtest.me/fake/sites/crm",
		mainFrameID: mainFrame,
		childFrames: []*cdp.Frame{{
			ID:       billingFrame,
			ParentID: mainFrame,
			Name:     "Billing Preview",
			URL:      "https://hugo.localtest.me/fake/sites/crm/billing-embed",
		}},
		axByFrame: map[cdp.FrameID][]*accessibility.Node{
			mainFrame:    mainNodes,
			billingFrame: billingNodes,
		},
		domByBackendID: map[cdp.BackendNodeID]*cdp.Node{
			112: {
				BackendNodeID: 112,
				LocalName:     "input",
				Attributes:    []string{"type", "text", "name", "filter", "id", "filter-leads", "placeholder", "Filter leads"},
			},
			300: {
				BackendNodeID: 300,
				LocalName:     "iframe",
				FrameID:       billingFrame,
				Attributes:    []string{"title", "Billing Preview"},
			},
		},
		screenshotPNG: []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A},
	}
}

// TestAC1_FixtureCRMLeadsRefStabilityGoldenAndIframes verifies AC-1:
// Given the fixture CRM leads page, when snapshotted twice, then the Export
// button has the same ref both times (plus golden snapshot output, iframe
// inclusion, single per-browser ref counter, stale ref error, and real
// Chromium end-to-end verification when Chrome is installed).
func TestAC1_FixtureCRMLeadsRefStabilityGoldenAndIframes(t *testing.T) {
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
	state := buildFixtureCRMAXState(false, false)
	sess, _ := openMockCDPSession(t, state)

	tracker := taint.New()
	svc := snapshot.NewService(snapshot.Config{
		Clock: clk,
		Taint: tracker,
	})

	ctx := ports.WithAccount(context.Background(), "acme")

	// Snapshot #1 — compare against golden snapshot of the 25-lead CRM + iframe.
	snap1, err := svc.CaptureCDP(ctx, sess, snapshot.Options{
		AccountID: "acme",
		BotID:     "atlas",
		RunID:     "run-ac1",
	})
	if err != nil {
		t.Fatalf("CaptureCDP #1: %v", err)
	}
	if !snap1.Tainted {
		t.Fatal("snap1.Tainted = false, want true")
	}
	if tainted, err := tracker.Tainted(ctx, "run-ac1"); err != nil || !tainted {
		t.Fatalf("taint tracker Tainted(run-ac1) = (%v, %v), want (true, nil)", tainted, err)
	}

	goldenPath := filepath.Join("testdata", "crm_leads.golden.txt")
	wantGoldenBytes, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden %s: %v", goldenPath, err)
	}
	wantGolden := strings.TrimRight(string(wantGoldenBytes), "\n")
	if snap1.Compact != wantGolden {
		t.Fatalf("golden snapshot mismatch:\n--- GOT ---\n%s\n--- WANT ---\n%s", snap1.Compact, wantGolden)
	}

	export1, ok := snap1.FindByRoleAndName("button", "Export CSV")
	if !ok || export1.Ref == "" {
		t.Fatalf("Export CSV button missing in snap1: ok=%v node=%+v", ok, export1)
	}
	iframeBtn1, ok := snap1.FindByRoleAndName("button", "Download Receipt")
	if !ok || iframeBtn1.Ref == "" {
		t.Fatalf("iframe Download Receipt button missing in snap1: ok=%v", ok)
	}
	if iframeBtn1.Ref == export1.Ref {
		t.Fatalf("iframe button collided with main-frame button ref %q", export1.Ref)
	}

	// Snapshot #2 — insert a dynamic banner above Export CSV; Export CSV MUST
	// keep the exact same ref because its backend DOM node is still alive!
	nextState := buildFixtureCRMAXState(true, false)
	state.mu.Lock()
	state.axByFrame = nextState.axByFrame
	state.mu.Unlock()

	snap2, err := svc.CaptureCDP(ctx, sess, snapshot.Options{
		AccountID: "acme",
		BotID:     "atlas",
		RunID:     "run-ac1",
	})
	if err != nil {
		t.Fatalf("CaptureCDP #2: %v", err)
	}

	export2, ok := snap2.FindByRoleAndName("button", "Export CSV")
	if !ok {
		t.Fatal("Export CSV button missing in snap2")
	}
	if export2.Ref != export1.Ref {
		t.Fatalf("Export CSV ref changed across snapshots: snap1=%q snap2=%q", export1.Ref, export2.Ref)
	}
	iframeBtn2, ok := snap2.FindByRoleAndName("button", "Download Receipt")
	if !ok || iframeBtn2.Ref != iframeBtn1.Ref {
		t.Fatalf("iframe button ref changed across snapshots: snap1=%q snap2=%v", iframeBtn1.Ref, iframeBtn2)
	}
	bannerNode, ok := snap2.FindByRoleAndName("status", "Synced 25 leads")
	if !ok || bannerNode.Ref == "" || bannerNode.Ref == export1.Ref {
		t.Fatalf("new banner node should receive a fresh monotonic ref, got %+v", bannerNode)
	}

	// Resolve live ref (both bare "e7" and bracketed "[e7]") before removal.
	target, err := svc.ResolveRef(sess.ID(), snapshot.FormatRef(export1.Ref))
	if err != nil {
		t.Fatalf("ResolveRef live export button: %v", err)
	}
	if target.BackendNodeID != 113 || target.FrameID != "frame-main" {
		t.Fatalf("ResolveRef target = %+v, want BackendNodeID=113 FrameID=frame-main", target)
	}

	// Snapshot #3 — remove Export CSV from DOM; resolving old ref must return
	// StaleRefError ("stale_ref") telling the model to snapshot again.
	removedState := buildFixtureCRMAXState(true, true)
	state.mu.Lock()
	state.axByFrame = removedState.axByFrame
	state.mu.Unlock()

	if _, err := svc.CaptureCDP(ctx, sess, snapshot.Options{AccountID: "acme", BotID: "atlas", RunID: "run-ac1"}); err != nil {
		t.Fatalf("CaptureCDP #3: %v", err)
	}

	_, err = svc.ResolveRef(sess.ID(), export1.Ref)
	if !snapshot.IsStaleRef(err) || !errors.Is(err, snapshot.ErrStaleRef) || !errors.Is(err, ports.ErrUnknownElementRef) {
		t.Fatalf("ResolveRef after removal err = %v, want ErrStaleRef / ErrUnknownElementRef", err)
	}
	var staleErr *snapshot.StaleRefError
	if !errors.As(err, &staleErr) {
		t.Fatalf("expected *snapshot.StaleRefError, got %T", err)
	}
	if staleErr.Code != snapshot.StaleRefCode {
		t.Fatalf("staleErr.Code = %q, want %q", staleErr.Code, snapshot.StaleRefCode)
	}
	if !strings.Contains(staleErr.Error(), "browser_snapshot") {
		t.Fatalf("stale ref message must tell model to call browser_snapshot again, got: %q", staleErr.Error())
	}

	// Real headless Chromium end-to-end verification (skipped only if Chrome binary is absent).
	if chromeBin, err := chrome.ResolveChromeBinary(""); err == nil {
		t.Run("RealChromiumCRMLeadsAndIframeRefStability", func(t *testing.T) {
			realCtx, cancel := context.WithTimeout(ports.WithAccount(context.Background(), "acme"), 45*time.Second)
			defer cancel()

			// Serve a real HTML CRM page with 25 leads, Export CSV button, and a real child iframe.
			mux := http.NewServeMux()
			mux.HandleFunc("/fake/sites/crm", func(w http.ResponseWriter, _ *http.Request) {
				var rows strings.Builder
				for i, lead := range fixtureCRMLeads {
					fmt.Fprintf(&rows, "<tr><td>%d</td><td>%s</td></tr>", i+1, lead)
				}
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				fmt.Fprintf(w, `<!doctype html>
<html><head><title>Acme CRM — Leads (25)</title></head>
<body>
  <nav aria-label="Main"><a href="#leads" aria-current="page">Leads</a><a href="#deals">Deals</a></nav>
  <main>
    <h1>CRM Leads (25 active)</h1>
    <label for="filter">Filter leads</label>
    <input id="filter" name="filter" type="text" placeholder="Filter leads" />
    <button id="export-btn" type="button">Export CSV</button>
    <table aria-label="Leads Table"><tbody>%s</tbody></table>
    <iframe title="Billing Preview" src="/fake/sites/crm/embed"></iframe>
  </main>
</body></html>`, rows.String())
			})
			mux.HandleFunc("/fake/sites/crm/embed", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = io.WriteString(w, `<!doctype html>
<html><head><title>Billing Preview</title></head>
<body><h2>Invoice Summary</h2><button type="button">Download Receipt</button></body></html>`)
			})
			site := httptest.NewServer(mux)
			defer site.Close()

			homeDir := t.TempDir()
			chromeMgr, err := chrome.NewManager(chrome.Config{
				HomeDir:    homeDir,
				ComputerID: "comp-snap-ac1-real",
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
				AccountID:  "acme",
				BotID:      "atlas",
				RunID:      "run-real-ac1",
				ComputerID: "comp-snap-ac1-real",
				Headless:   true,
			})
			if err != nil {
				t.Fatalf("session.Open: %v", err)
			}
			defer func() { _ = realSess.Close() }()

			if err := realSess.RunContext(realCtx,
				chromedp.Navigate(site.URL+"/fake/sites/crm"),
				chromedp.WaitVisible(chromedp.ID("export-btn")),
			); err != nil {
				t.Fatalf("navigate to fixture CRM: %v", err)
			}

			// Wait briefly for child iframe to finish loading its document.
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				frames, _ := realSess.RefreshFrames(realCtx)
				if len(frames) >= 2 && strings.Contains(frames[1].URL, "/embed") {
					break
				}
				time.Sleep(50 * time.Millisecond)
			}

			realSvc := snapshot.NewService(snapshot.Config{Clock: clk})
			rs1, err := realSvc.CaptureCDP(realCtx, realSess, snapshot.Options{AccountID: "acme", BotID: "atlas", RunID: "run-real-ac1"})
			if err != nil {
				t.Fatalf("real CaptureCDP #1: %v", err)
			}
			rs2, err := realSvc.CaptureCDP(realCtx, realSess, snapshot.Options{AccountID: "acme", BotID: "atlas", RunID: "run-real-ac1"})
			if err != nil {
				t.Fatalf("real CaptureCDP #2: %v", err)
			}

			exp1, ok1 := rs1.FindByRoleAndName("button", "Export CSV")
			exp2, ok2 := rs2.FindByRoleAndName("button", "Export CSV")
			if !ok1 || !ok2 || exp1.Ref == "" {
				t.Fatalf("Export CSV missing in real Chrome snapshots: ok1=%v ok2=%v\n%s", ok1, ok2, rs1.Compact)
			}
			if exp1.Ref != exp2.Ref {
				t.Fatalf("real Chrome Export CSV ref drifted: snap1=%q snap2=%q", exp1.Ref, exp2.Ref)
			}
			if receipt, ok := rs1.FindByRoleAndName("button", "Download Receipt"); !ok || receipt.Ref == "" {
				t.Fatalf("real Chrome iframe button 'Download Receipt' missing from snapshot:\n%s", rs1.Compact)
			}
		})
	}
}

// TestAC2_FilledPasswordAndSensitiveFieldsMaskedInTreeAndEventLog verifies AC-2:
// Given a filled password field (plus OTP, card, token, and fields identified by
// type, autocomplete, name, id, placeholder, and label), when snapshotted, then
// its value is empty in the tree, compact output, structured logs, AND the
// persisted SQLite event log, while the run is marked untrusted/tainted.
func TestAC2_FilledPasswordAndSensitiveFieldsMaskedInTreeAndEventLog(t *testing.T) {
	const (
		secretPassword    = "Sup3rS3cretP@ss!"
		secretOTP         = "482910"
		secretCard        = "4111-2222-3333-4444"
		secretCVV         = "987"
		secretToken       = "sk-live-secret9876543210"
		secretByID        = "991234"
		secretByPlacehold = "card-holder-pin-7744"
		secretByLabel     = "ghp_ExampleSecretToken123456"
		safeEmail         = "owner@acme.test"
		safeFilter        = "Qualified"
	)

	// 1. Unit-verify all six sensitive signal dimensions + false-positive guards.
	t.Run("AllSixSensitiveSignalsAndNonSensitiveGuards", func(t *testing.T) {
		cases := []struct {
			desc      string
			sig       snapshot.FieldSignals
			wantSens  bool
			wantCause snapshot.SensitiveReason
		}{
			{
				desc:      "by HTML type=password",
				sig:       snapshot.FieldSignals{Role: "textbox", Type: "password", Value: secretPassword},
				wantSens:  true,
				wantCause: snapshot.SensitiveReasonType,
			},
			{
				desc:      "by autocomplete=one-time-code",
				sig:       snapshot.FieldSignals{Role: "textbox", Type: "text", Autocomplete: "one-time-code", Value: secretOTP},
				wantSens:  true,
				wantCause: snapshot.SensitiveReasonAutocomplete,
			},
			{
				desc:      "by autocomplete=section-billing cc-number",
				sig:       snapshot.FieldSignals{Role: "textbox", Type: "text", Autocomplete: "section-billing cc-number", Value: secretCard},
				wantSens:  true,
				wantCause: snapshot.SensitiveReasonAutocomplete,
			},
			{
				desc:      "by name attribute (card_cvv)",
				sig:       snapshot.FieldSignals{Role: "textbox", Type: "text", Name: "card_cvv", Value: secretCVV},
				wantSens:  true,
				wantCause: snapshot.SensitiveReasonName,
			},
			{
				desc:      "by id attribute (mfaPinInput)",
				sig:       snapshot.FieldSignals{Role: "textbox", Type: "text", ID: "mfaPinInput", Value: secretByID},
				wantSens:  true,
				wantCause: snapshot.SensitiveReasonID,
			},
			{
				desc:      "by placeholder attribute (Enter API token)",
				sig:       snapshot.FieldSignals{Role: "textbox", Type: "text", Placeholder: "Enter API token", Value: secretByPlacehold},
				wantSens:  true,
				wantCause: snapshot.SensitiveReasonPlaceholder,
			},
			{
				desc:      "by masked bullet placeholder",
				sig:       snapshot.FieldSignals{Role: "textbox", Type: "text", Placeholder: "•••• •••• •••• ••••", Value: secretCard},
				wantSens:  true,
				wantCause: snapshot.SensitiveReasonPlaceholder,
			},
			{
				desc:      "by accessible label (Personal access token)",
				sig:       snapshot.FieldSignals{Role: "textbox", Type: "text", Label: "Personal access token", Value: secretByLabel},
				wantSens:  true,
				wantCause: snapshot.SensitiveReasonLabel,
			},
			{
				desc:      "by value secret pattern backstop",
				sig:       snapshot.FieldSignals{Role: "textbox", Type: "text", Label: "Notes", Value: secretToken},
				wantSens:  true,
				wantCause: snapshot.SensitiveReasonValuePattern,
			},
			{
				desc:     "non-sensitive Email textbox retains value",
				sig:      snapshot.FieldSignals{Role: "textbox", Type: "email", Autocomplete: "username", Name: "email", ID: "user-email", Placeholder: "you@company.com", Label: "Email", Value: safeEmail},
				wantSens: false,
			},
			{
				desc:     "non-sensitive Shipping address (pin substring inside shipping must NOT trigger)",
				sig:      snapshot.FieldSignals{Role: "textbox", Type: "text", Name: "shipping_address", ID: "shipping", Label: "Shipping address", Value: "123 Main St"},
				wantSens: false,
			},
			{
				desc:     "non-input Forgot Password button is NOT sensitive",
				sig:      snapshot.FieldSignals{Role: "button", Label: "Forgot Password"},
				wantSens: false,
			},
		}

		for _, tc := range cases {
			got, reason := snapshot.ClassifySensitive(tc.sig)
			if got != tc.wantSens {
				t.Errorf("%s: ClassifySensitive = (%v, %q), want (%v, %q)", tc.desc, got, reason, tc.wantSens, tc.wantCause)
			}
			if tc.wantCause != "" && reason != tc.wantCause {
				t.Errorf("%s: reason = %q, want %q", tc.desc, reason, tc.wantCause)
			}
		}
	})

	// 2. Full CDP snapshot + loop.ToolRegistry + real SQLite eventlog + slog verification.
	const mainFrame cdp.FrameID = "frame-login"
	loginState := &mockCDPPageState{
		title:       "Acme SSO Login & Vault",
		url:         "https://hugo.localtest.me/fake/sites/login",
		mainFrameID: mainFrame,
		axByFrame: map[cdp.FrameID][]*accessibility.Node{
			mainFrame: {
				{
					NodeID:   "root",
					Role:     axStr(accessibility.ValueTypeRole, "RootWebArea"),
					Name:     axStr(accessibility.ValueTypeComputedString, "Acme SSO Login & Vault"),
					ChildIDs: []accessibility.NodeID{"email", "pw", "otp", "card", "cvv", "id-pin", "ph-tok", "lbl-tok", "filter", "submit"},
					Properties: []*accessibility.Property{
						{Name: "url", Value: axStr(accessibility.ValueTypeString, "https://hugo.localtest.me/fake/sites/login")},
					},
				},
				{
					NodeID:           "email",
					Role:             axStr(accessibility.ValueTypeRole, "textbox"),
					Name:             axStr(accessibility.ValueTypeComputedString, "Email"),
					Value:            axStr(accessibility.ValueTypeString, safeEmail),
					BackendDOMNodeID: 501,
				},
				{
					// Filled password field WITH a child StaticText mirror (as Chromium produces).
					NodeID:           "pw",
					Role:             axStr(accessibility.ValueTypeRole, "textbox"),
					Name:             axStr(accessibility.ValueTypeComputedString, "Account Access"),
					Value:            axStr(accessibility.ValueTypeString, secretPassword),
					BackendDOMNodeID: 502,
					ChildIDs:         []accessibility.NodeID{"pw-child-text"},
				},
				{
					NodeID: "pw-child-text",
					Role:   axStr(accessibility.ValueTypeRole, "StaticText"),
					Name:   axStr(accessibility.ValueTypeComputedString, secretPassword),
				},
				{
					// Detected by autocomplete=one-time-code.
					NodeID:           "otp",
					Role:             axStr(accessibility.ValueTypeRole, "textbox"),
					Name:             axStr(accessibility.ValueTypeComputedString, "Step 2"),
					Value:            axStr(accessibility.ValueTypeString, secretOTP),
					BackendDOMNodeID: 503,
				},
				{
					// Detected by autocomplete=cc-number.
					NodeID:           "card",
					Role:             axStr(accessibility.ValueTypeRole, "textbox"),
					Name:             axStr(accessibility.ValueTypeComputedString, "Payment Method"),
					Value:            axStr(accessibility.ValueTypeString, secretCard),
					BackendDOMNodeID: 504,
				},
				{
					// Detected by name=cvv.
					NodeID:           "cvv",
					Role:             axStr(accessibility.ValueTypeRole, "textbox"),
					Name:             axStr(accessibility.ValueTypeComputedString, "Three Digits"),
					Value:            axStr(accessibility.ValueTypeString, secretCVV),
					BackendDOMNodeID: 505,
				},
				{
					// Detected by id=account_pin_field.
					NodeID:           "id-pin",
					Role:             axStr(accessibility.ValueTypeRole, "textbox"),
					Name:             axStr(accessibility.ValueTypeComputedString, "Verify"),
					Value:            axStr(accessibility.ValueTypeString, secretByID),
					BackendDOMNodeID: 506,
				},
				{
					// Detected by placeholder="Paste API token".
					NodeID:           "ph-tok",
					Role:             axStr(accessibility.ValueTypeRole, "textbox"),
					Name:             axStr(accessibility.ValueTypeComputedString, "Integration"),
					Value:            axStr(accessibility.ValueTypeString, secretByPlacehold),
					BackendDOMNodeID: 507,
				},
				{
					// Detected by accessible label="Secret API Key".
					NodeID:           "lbl-tok",
					Role:             axStr(accessibility.ValueTypeRole, "textbox"),
					Name:             axStr(accessibility.ValueTypeComputedString, "Secret API Key"),
					Value:            axStr(accessibility.ValueTypeString, secretByLabel),
					BackendDOMNodeID: 508,
				},
				{
					NodeID:           "filter",
					Role:             axStr(accessibility.ValueTypeRole, "textbox"),
					Name:             axStr(accessibility.ValueTypeComputedString, "Filter leads"),
					Value:            axStr(accessibility.ValueTypeString, safeFilter),
					BackendDOMNodeID: 509,
				},
				{
					NodeID:           "submit",
					Role:             axStr(accessibility.ValueTypeRole, "button"),
					Name:             axStr(accessibility.ValueTypeComputedString, "Sign in"),
					BackendDOMNodeID: 510,
				},
			},
		},
		domByBackendID: map[cdp.BackendNodeID]*cdp.Node{
			501: {BackendNodeID: 501, LocalName: "input", Attributes: []string{"type", "email", "name", "email", "id", "email"}},
			502: {BackendNodeID: 502, LocalName: "input", Attributes: []string{"type", "password", "name", "f1", "id", "f1"}},
			503: {BackendNodeID: 503, LocalName: "input", Attributes: []string{"type", "text", "autocomplete", "one-time-code"}},
			504: {BackendNodeID: 504, LocalName: "input", Attributes: []string{"type", "text", "autocomplete", "section-pay cc-number"}},
			505: {BackendNodeID: 505, LocalName: "input", Attributes: []string{"type", "text", "name", "cvv"}},
			506: {BackendNodeID: 506, LocalName: "input", Attributes: []string{"type", "text", "id", "account_pin_field"}},
			507: {BackendNodeID: 507, LocalName: "input", Attributes: []string{"type", "text", "placeholder", "Paste API token"}},
			508: {BackendNodeID: 508, LocalName: "input", Attributes: []string{"type", "text", "name", "field8"}},
			509: {BackendNodeID: 509, LocalName: "input", Attributes: []string{"type", "text", "name", "filter"}},
		},
	}

	sess, _ := openMockCDPSession(t, loginState)
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 15, 5, 0, 0, time.UTC))
	logBuf := &syncBuffer{}
	logger := telemetry.NewLogger("hugod", telemetry.WithLogOutput(logBuf), telemetry.WithLogMinLevel(slog.LevelInfo))
	tracker := taint.New()

	svc := snapshot.NewService(snapshot.Config{
		Clock:  clk,
		Logger: logger,
		Taint:  tracker,
	})

	ctx := ports.WithAccount(context.Background(), "acme")

	// Direct capture assertions.
	snap, err := svc.CaptureCDP(ctx, sess, snapshot.Options{
		AccountID: "acme",
		BotID:     "atlas",
		RunID:     "run-ac2",
	})
	if err != nil {
		t.Fatalf("CaptureCDP login page: %v", err)
	}
	if !snap.Tainted {
		t.Fatal("snap.Tainted = false, want true")
	}

	// Non-sensitive fields retain their values; all sensitive fields have Value == "".
	emailNode, ok := snap.FindByRoleAndName("textbox", "Email")
	if !ok || emailNode.Value != safeEmail || emailNode.Sensitive {
		t.Fatalf("Email node unexpected: ok=%v node=%+v", ok, emailNode)
	}
	filterNode, ok := snap.FindByRoleAndName("textbox", "Filter leads")
	if !ok || filterNode.Value != safeFilter || filterNode.Sensitive {
		t.Fatalf("Filter node unexpected: ok=%v node=%+v", ok, filterNode)
	}

	sensitiveNames := []string{"Account Access", "Step 2", "Payment Method", "Three Digits", "Verify", "Integration", "Secret API Key"}
	for _, name := range sensitiveNames {
		n, found := snap.FindByRoleAndName("textbox", name)
		if !found {
			t.Fatalf("sensitive textbox %q missing from snapshot", name)
		}
		if !n.Sensitive {
			t.Errorf("textbox %q Sensitive = false, want true", name)
		}
		if n.Value != "" {
			t.Errorf("textbox %q Value = %q, want empty string", name, n.Value)
		}
		if len(n.Children) != 0 {
			t.Errorf("textbox %q retained %d child nodes (could leak text mirror)", name, len(n.Children))
		}
		if !svc.Refs(sess.ID()).IsSensitiveRef(n.Ref) {
			t.Errorf("RefStore.IsSensitiveRef(%q) = false, want true", n.Ref)
		}
	}

	// Check ports.BrowserSnapshot conversion as well.
	portsSnap := snap.ToPortsSnapshot()
	if !portsSnap.Tainted {
		t.Fatal("portsSnap.Tainted = false, want true")
	}

	// Dispatch browser_snapshot through loop.ToolRegistry and persist tool events
	// into a real SQLite internal/bot/eventlog.Log to verify zero leakage in event log!
	evStore, err := app.OpenSQLiteStore(ctx, ":memory:", nil)
	if err != nil {
		t.Fatalf("app.OpenSQLiteStore: %v", err)
	}
	defer func() { _ = evStore.Close() }()

	evLog, err := eventlog.New(ctx, evStore.DB(), eventlog.Config{
		DeviceID: "dev-ac2",
		Clock:    clk,
		Logger:   slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("eventlog.New: %v", err)
	}
	defer func() { _ = evLog.Close() }()

	reg := loop.NewToolRegistry()
	if err := svc.RegisterTools(reg, func(_ context.Context, _ loop.ToolContext) (snapshot.ToolTarget, error) {
		return snapshot.ToolTarget{CDP: sess}, nil
	}); err != nil {
		t.Fatalf("RegisterTools: %v", err)
	}

	toolRes, err := reg.Dispatch(ctx, loop.ToolContext{
		AccountID:      "acme",
		BotID:          "atlas",
		ConversationID: "conv-ac2",
		RunID:          "run-ac2-tool",
		Call: ports.ToolCall{
			ID:        "call-snap-1",
			Name:      snapshot.ToolNameSnapshot,
			Arguments: json.RawMessage(`{}`),
		},
	})
	if err != nil {
		t.Fatalf("ToolRegistry.Dispatch(browser_snapshot): %v", err)
	}
	if !toolRes.Untrusted || toolRes.Source != string(taint.SourceBrowser) {
		t.Fatalf("toolRes taint markers = (Untrusted=%v, Source=%q), want (true, %q)", toolRes.Untrusted, toolRes.Source, taint.SourceBrowser)
	}
	if tainted, err := tracker.Tainted(ctx, "run-ac2-tool"); err != nil || !tainted {
		t.Fatalf("taint tracker Tainted(run-ac2-tool) = (%v, %v), want (true, nil)", tainted, err)
	}

	// Persist tool.started + tool.finished into the real SQLite event log.
	if _, err := evLog.Append(ctx, eventlog.AppendRequest{
		BotID:          "atlas",
		ConversationID: "conv-ac2",
		RunID:          "run-ac2-tool",
		At:             clk.Now(),
		Event: gen.ToolStartedEvent{
			CallID: "call-snap-1",
			Tool:   snapshot.ToolNameSnapshot,
			Kind:   string(ports.ActionKindRead),
		},
	}); err != nil {
		t.Fatalf("eventlog.Append tool.started: %v", err)
	}
	if _, err := evLog.Append(ctx, eventlog.AppendRequest{
		BotID:          "atlas",
		ConversationID: "conv-ac2",
		RunID:          "run-ac2-tool",
		At:             clk.Now(),
		Event: gen.ToolFinishedEvent{
			CallID:   "call-snap-1",
			Tool:     snapshot.ToolNameSnapshot,
			Kind:     string(ports.ActionKindRead),
			Summary:  toolRes.Summary,
			Decision: string(ports.PolicyOutcomeAllow),
			Outcome:  "ok",
		},
	}); err != nil {
		t.Fatalf("eventlog.Append tool.finished: %v", err)
	}

	// Read back every persisted event from SQLite.
	persisted, err := evLog.EventsAfter(ctx, 0, 100, 1<<20)
	if err != nil {
		t.Fatalf("eventlog.EventsAfter: %v", err)
	}
	if len(persisted) != 2 {
		t.Fatalf("persisted event count = %d, want 2", len(persisted))
	}

	snapJSON, _ := json.Marshal(snap)
	portsJSON, _ := json.Marshal(portsSnap)
	toolJSON, _ := json.Marshal(toolRes)
	eventsJSON, _ := json.Marshal(persisted)
	logsText := logBuf.String()

	allSecrets := []string{
		secretPassword,
		secretOTP,
		secretCard,
		secretCVV,
		secretToken,
		secretByID,
		secretByPlacehold,
		secretByLabel,
	}
	// Verify structured brw.brw_snapshot log carries required HUGO observability fields
	// and strip wall-clock/trace metadata before checking for short numeric secrets.
	slogPayload := slogPayloadJSON(t, logsText, true)

	sinks := map[string]string{
		"snapshot_json":    string(snapJSON),
		"snapshot_compact": snap.Compact,
		"ports_snapshot":   string(portsJSON),
		"tool_result":      string(toolJSON),
		"sqlite_event_log": string(eventsJSON),
		"structured_slog":  slogPayload,
	}
	for _, secret := range allSecrets {
		for sinkName, content := range sinks {
			if strings.Contains(content, secret) {
				t.Fatalf("SECRET LEAKED into %s: found %q", sinkName, secret)
			}
		}
	}

	// Real headless Chromium filled password + OTP masking check.
	if chromeBin, err := chrome.ResolveChromeBinary(""); err == nil {
		t.Run("RealChromiumFilledPasswordAndOTPMasked", func(t *testing.T) {
			realCtx, cancel := context.WithTimeout(ports.WithAccount(context.Background(), "acme"), 45*time.Second)
			defer cancel()

			const realSecretPW = "RealChromeP@ss99!"
			const realSecretOTP = "654321"
			site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				fmt.Fprintf(w, `<!doctype html>
<html><head><title>Real Login Form</title></head>
<body>
  <form>
    <label for="u">Email</label>
    <input id="u" name="email" type="email" value="owner@acme.test" />
    <label for="p">Password</label>
    <input id="p" name="password" type="password" value="%s" />
    <label for="c">Verification code</label>
    <input id="c" name="otp_code" type="text" autocomplete="one-time-code" value="%s" />
    <button type="submit">Sign in</button>
  </form>
</body></html>`, realSecretPW, realSecretOTP)
			}))
			defer site.Close()

			homeDir := t.TempDir()
			chromeMgr, err := chrome.NewManager(chrome.Config{
				HomeDir:    homeDir,
				ComputerID: "comp-snap-ac2-real",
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
				AccountID:  "acme",
				BotID:      "atlas",
				RunID:      "run-real-ac2",
				ComputerID: "comp-snap-ac2-real",
				Headless:   true,
			})
			if err != nil {
				t.Fatalf("session.Open: %v", err)
			}
			defer func() { _ = realSess.Close() }()

			if err := realSess.RunContext(realCtx,
				chromedp.Navigate(site.URL),
				chromedp.WaitVisible(chromedp.ID("p")),
			); err != nil {
				t.Fatalf("navigate real login page: %v", err)
			}

			realLogBuf := &syncBuffer{}
			realSvc := snapshot.NewService(snapshot.Config{
				Clock:  clk,
				Logger: telemetry.NewLogger("hugod", telemetry.WithLogOutput(realLogBuf)),
			})
			rs, err := realSvc.CaptureCDP(realCtx, realSess, snapshot.Options{AccountID: "acme", BotID: "atlas", RunID: "run-real-ac2"})
			if err != nil {
				t.Fatalf("real CaptureCDP login: %v", err)
			}

			pwNode, ok := rs.FindByRoleAndName("textbox", "Password")
			if !ok {
				t.Fatalf("Password textbox missing from real Chrome snapshot:\n%s", rs.Compact)
			}
			if !pwNode.Sensitive || pwNode.Value != "" {
				t.Fatalf("real Chrome Password node not masked: %+v", pwNode)
			}
			otpNode, ok := rs.FindByRoleAndName("textbox", "Verification code")
			if !ok {
				t.Fatalf("Verification code textbox missing from real Chrome snapshot:\n%s", rs.Compact)
			}
			if !otpNode.Sensitive || otpNode.Value != "" {
				t.Fatalf("real Chrome OTP node not masked: %+v", otpNode)
			}

			rsJSON, _ := json.Marshal(rs)
			realSlogPayload := slogPayloadJSON(t, realLogBuf.String(), true)
			for _, secret := range []string{realSecretPW, realSecretOTP, "••••"} {
				if strings.Contains(string(rsJSON), secret) || strings.Contains(rs.Compact, secret) || strings.Contains(realSlogPayload, secret) {
					t.Fatalf("real Chrome snapshot leaked secret/mask %q", secret)
				}
			}
		})
	}
}

func slogPayloadJSON(t *testing.T, logsText string, requireSnapshotEvent bool) string {
	t.Helper()
	var foundSnapLog bool
	var sanitized []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(logsText), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("invalid slog JSON line %q: %v", line, err)
		}
		if rec["msg"] == "brw.brw_snapshot" {
			foundSnapLog = true
			for _, field := range []string{"ts", "level", "msg", "service", "version", "commit", "account_id", "bot_id", "run_id", "outcome"} {
				if _, ok := rec[field]; !ok {
					t.Errorf("brw.brw_snapshot log missing required field %q: %s", field, line)
				}
			}
		}
		clean := make(map[string]any, len(rec))
		for k, v := range rec {
			switch k {
			case "ts", "commit", "trace_id", "span_id":
				continue
			default:
				clean[k] = v
			}
		}
		sanitized = append(sanitized, clean)
	}
	if requireSnapshotEvent && !foundSnapLog {
		t.Fatalf("expected brw.brw_snapshot structured log record, got:\n%s", logsText)
	}
	raw, _ := json.Marshal(sanitized)
	return string(raw)
}

// callMCPFake sends a JSON-RPC 2.0 tools/call request to one of hugo-fakes'
// /fake/browser-mcp/* Streamable-HTTP endpoints and decodes ports.MCPToolResult.
func callMCPFake(t *testing.T, endpoint, sessionID, toolName string, args map[string]any) (*ports.MCPToolResult, string) {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      toolName,
			"arguments": args,
		},
	})
	if err != nil {
		t.Fatalf("marshal rpc: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if sessionID != "" {
		req.Header.Set("Mcp-Session-Id", sessionID)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s (%s): %v", endpoint, toolName, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST %s (%s) status=%d body=%s", endpoint, toolName, resp.StatusCode, string(raw))
	}
	var rpcResp struct {
		Result *ports.MCPToolResult `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &rpcResp); err != nil {
		t.Fatalf("unmarshal rpc response (%s): %v body=%s", toolName, err, string(raw))
	}
	if rpcResp.Error != nil {
		t.Fatalf("rpc error on %s (%s): %d %s", endpoint, toolName, rpcResp.Error.Code, rpcResp.Error.Message)
	}
	return rpcResp.Result, resp.Header.Get("Mcp-Session-Id")
}

func initMCPFake(t *testing.T, endpoint string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      0,
		"method":  "initialize",
		"params":  map[string]any{"protocolVersion": "2025-03-26"},
	})
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("new init req: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST initialize %s: %v", endpoint, err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("initialize %s status=%d", endpoint, resp.StatusCode)
	}
	return resp.Header.Get("Mcp-Session-Id")
}

// TestAC3_CR007MultiBackendNormalizationPolicyAndConcurrency verifies AC-3 and
// both CR-007 amendment acceptance criteria:
//  1. Normalizing accessibility snapshots from all four Browser MCP fake backends
//     (playwright-mcp, chrome-devtools-mcp, browserbase-mcp, kernel-mcp) with
//     stable refs, password masking, and untrusted DOM taint marking.
//  2. Enforcing routing policy snapshot_first and screenshot_mode
//     (disabled | on_demand | always) with clear refusal directing the model to
//     browser_snapshot when disabled and capping screenshots at 3 images in context.
//  3. Per-browser ref counter isolation, frame invalidation, and race-free concurrency.
func TestAC3_CR007MultiBackendNormalizationPolicyAndConcurrency(t *testing.T) {
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 15, 10, 0, 0, time.UTC))

	// CR-007 AC-1: All four Browser MCP fake backends (live HTTP doubles + raw unmasked payload defense-in-depth).
	t.Run("CR007_AllFourBrowserMCPBackendsNormalizedWithStableRefsAndPasswordMasking", func(t *testing.T) {
		fakesSrv := httptest.NewServer(browsermcp.NewHandler())
		defer fakesSrv.Close()

		type backendCase struct {
			kind       ports.BrowserBackendKind
			endpoint   string
			navTool    string
			snapTool   string
			createTool string
			createArgs map[string]any
		}

		cases := []backendCase{
			{
				kind:     ports.BrowserBackendPlaywrightMCP,
				endpoint: fakesSrv.URL + "/fake/browser-mcp/playwright",
				navTool:  "browser_navigate",
				snapTool: "browser_snapshot",
			},
			{
				kind:     ports.BrowserBackendChromeDevToolsMCP,
				endpoint: fakesSrv.URL + "/fake/browser-mcp/devtools",
				navTool:  "navigate_page",
				snapTool: "take_snapshot",
			},
			{
				kind:       ports.BrowserBackendBrowserbaseMCP,
				endpoint:   fakesSrv.URL + "/fake/browser-mcp/browserbase",
				createTool: "browserbase_session_create",
				createArgs: map[string]any{"url": "https://hugo.localtest.me/fake/sites/login"},
				navTool:    "browser_navigate",
				snapTool:   "browser_snapshot",
			},
			{
				kind:       ports.BrowserBackendKernelMCP,
				endpoint:   fakesSrv.URL + "/fake/browser-mcp/kernel",
				createTool: "kernel_browser_create",
				createArgs: map[string]any{"url": "https://hugo.localtest.me/fake/sites/login"},
				navTool:    "browser_navigate",
				snapTool:   "browser_snapshot",
			},
		}

		tracker := taint.New()
		svc := snapshot.NewService(snapshot.Config{Clock: clk, Taint: tracker})
		ctx := ports.WithAccount(context.Background(), "acme")

		for _, tc := range cases {
			t.Run(string(tc.kind), func(t *testing.T) {
				sid := initMCPFake(t, tc.endpoint)
				args := map[string]any{"url": "https://hugo.localtest.me/fake/sites/login"}
				if tc.createTool != "" {
					res, _ := callMCPFake(t, tc.endpoint, sid, tc.createTool, tc.createArgs)
					var m map[string]any
					if len(res.StructuredContent) > 0 && json.Unmarshal(res.StructuredContent, &m) == nil {
						if remoteID, ok := m["session_id"].(string); ok && remoteID != "" {
							args["session_id"] = remoteID
						}
					}
				}
				_, _ = callMCPFake(t, tc.endpoint, sid, tc.navTool, args)

				snapArgs := map[string]any{}
				if remoteID, ok := args["session_id"]; ok {
					snapArgs["session_id"] = remoteID
				}

				rawRes1, _ := callMCPFake(t, tc.endpoint, sid, tc.snapTool, snapArgs)
				rawRes2, _ := callMCPFake(t, tc.endpoint, sid, tc.snapTool, snapArgs)

				// Inject a simulated unmasked password value into StructuredContent to prove
				// BRW-SNAPSHOT masks it even if an upstream MCP server forgets to redact!
				const rawPW = "UpstreamUnmaskedP@ss42!"
				injectPasswordIntoStructured(rawRes1, rawPW)
				injectPasswordIntoStructured(rawRes2, rawPW)

				browserID := "browser-" + string(tc.kind)
				runID := "run-" + string(tc.kind)

				s1, err := svc.NormalizeMCPResult(ctx, browserID, tc.kind, rawRes1, snapshot.Options{
					AccountID: "acme",
					BotID:     "atlas",
					RunID:     runID,
				})
				if err != nil {
					t.Fatalf("NormalizeMCPResult #1 (%s): %v", tc.kind, err)
				}
				s2, err := svc.NormalizeMCPResult(ctx, browserID, tc.kind, rawRes2, snapshot.Options{
					AccountID: "acme",
					BotID:     "atlas",
					RunID:     runID,
				})
				if err != nil {
					t.Fatalf("NormalizeMCPResult #2 (%s): %v", tc.kind, err)
				}

				if !s1.Tainted || !s2.Tainted {
					t.Fatalf("%s: expected Tainted=true on normalized snapshots", tc.kind)
				}
				if tainted, err := tracker.Tainted(ctx, runID); err != nil || !tainted {
					t.Fatalf("%s: taint tracker Tainted(%q) = (%v, %v), want (true, nil)", tc.kind, runID, tainted, err)
				}

				btn1, ok1 := s1.FindByRoleAndName("button", "Sign in")
				btn2, ok2 := s2.FindByRoleAndName("button", "Sign in")
				if !ok1 || !ok2 || btn1.Ref == "" || btn1.Ref != btn2.Ref {
					t.Fatalf("%s: Sign in ref unstable or missing: s1=%+v s2=%+v", tc.kind, btn1, btn2)
				}
				pw1, okPW := s1.FindByRoleAndName("textbox", "Password")
				if !okPW || pw1.Ref == "" {
					t.Fatalf("%s: Password field missing in normalized snapshot:\n%s", tc.kind, s1.Compact)
				}
				if !pw1.Sensitive || pw1.Value != "" {
					t.Fatalf("%s: Password field not masked: %+v", tc.kind, pw1)
				}
				if strings.Contains(s1.Compact, rawPW) || strings.Contains(s2.Compact, rawPW) {
					t.Fatalf("%s: raw password leaked into compact snapshot", tc.kind)
				}

				// Resolve normalized ref back to backend metadata.
				resolved, err := svc.ResolveRef(browserID, btn1.Ref)
				if err != nil {
					t.Fatalf("%s: ResolveRef(%q): %v", tc.kind, btn1.Ref, err)
				}
				if resolved.BackendKind != tc.kind || resolved.NativeRef == "" {
					t.Fatalf("%s: unexpected resolved target %+v", tc.kind, resolved)
				}
			})
		}

		// Also verify raw format variants: Playwright YAML, Chrome DevTools uid= text,
		// raw CDP Accessibility.getFullAXTree JSON, and pkg/ports/browser/fake.Backend sessions.
		t.Run("PlaywrightYAML_DevToolsUID_CDPJSON_AndPortFakes", func(t *testing.T) {
			const yamlSecret = "YamlP@ssw0rd!"
			pwYAML := &ports.MCPToolResult{
				Content: []ports.MCPContent{{
					Type: "text",
					Text: strings.Join([]string{
						"Page URL: https://hugo.localtest.me/fake/sites/login",
						"Page Title: Acme Login",
						`- textbox "Email" [ref=e1]: owner@acme.test`,
						`- textbox "Password" [ref=e2]: ` + yamlSecret,
						`- button "Sign in" [ref=e3]`,
					}, "\n"),
				}},
			}
			ys, err := svc.NormalizeMCPResult(ctx, "yaml-browser", ports.BrowserBackendPlaywrightMCP, pwYAML, snapshot.Options{AccountID: "acme", BotID: "atlas", RunID: "run-yaml"})
			if err != nil {
				t.Fatalf("NormalizeMCPResult YAML: %v", err)
			}
			if pw, ok := ys.FindByRoleAndName("textbox", "Password"); !ok || !pw.Sensitive || pw.Value != "" {
				t.Fatalf("YAML password not masked: ok=%v node=%+v", ok, pw)
			}
			if strings.Contains(ys.Compact, yamlSecret) {
				t.Fatal("YAML password leaked into compact tree")
			}

			const uidSecret = "UidSecret999!"
			dtText := &ports.MCPToolResult{
				Content: []ports.MCPContent{{
					Type: "text",
					Text: strings.Join([]string{
						`uid=1_1 textbox "Email" value="owner@acme.test"`,
						`uid=1_2 textbox "Password" value="` + uidSecret + `"`,
						`uid=1_3 button "Sign in"`,
					}, "\n"),
				}},
			}
			ds, err := svc.NormalizeMCPResult(ctx, "dt-uid-browser", ports.BrowserBackendChromeDevToolsMCP, dtText, snapshot.Options{AccountID: "acme", BotID: "atlas", RunID: "run-dt-uid"})
			if err != nil {
				t.Fatalf("NormalizeMCPResult devtools uid: %v", err)
			}
			if pw, ok := ds.FindByRoleAndName("textbox", "Password"); !ok || !pw.Sensitive || pw.Value != "" {
				t.Fatalf("devtools uid password not masked: ok=%v node=%+v", ok, pw)
			}
			if strings.Contains(ds.Compact, uidSecret) {
				t.Fatal("devtools uid password leaked into compact tree")
			}

			const cdpSecret = "CdpJsonSecret!"
			cdpJSON := []byte(`{"nodes":[
				{"nodeId":"root","role":{"type":"role","value":"RootWebArea"},"name":{"type":"computedString","value":"CDP Login"}},
				{"nodeId":"e1","role":{"type":"role","value":"textbox"},"name":{"type":"computedString","value":"Password"},"value":{"type":"string","value":"` + cdpSecret + `"}},
				{"nodeId":"e2","role":{"type":"role","value":"button"},"name":{"type":"computedString","value":"Sign in"}}
			]}`)
			cs, err := svc.NormalizeCDPJSON(ctx, "cdp-json-browser", ports.BrowserBackendChromeDevToolsMCP, cdpJSON, ports.BrowserPageInfo{URL: "https://hugo.localtest.me/fake/sites/login"}, snapshot.Options{AccountID: "acme", BotID: "atlas", RunID: "run-cdp-json"})
			if err != nil {
				t.Fatalf("NormalizeCDPJSON: %v", err)
			}
			if pw, ok := cs.FindByRoleAndName("textbox", "Password"); !ok || !pw.Sensitive || pw.Value != "" {
				t.Fatalf("CDP JSON password not masked: ok=%v node=%+v", ok, pw)
			}
			if strings.Contains(cs.Compact, cdpSecret) {
				t.Fatal("CDP JSON password leaked into compact tree")
			}

			// Normalize directly from pkg/ports/browser/fake sessions for all 4 kinds.
			for _, kind := range []ports.BrowserBackendKind{
				ports.BrowserBackendPlaywrightMCP,
				ports.BrowserBackendChromeDevToolsMCP,
				ports.BrowserBackendBrowserbaseMCP,
				ports.BrowserBackendKernelMCP,
			} {
				var fb *browserfake.Backend
				if kind == ports.BrowserBackendChromeDevToolsMCP {
					fb = browserfake.NewBackend(kind, browserfake.WithEnabled(true))
				} else {
					fb = browserfake.NewBackend(kind)
				}
				openReq := ports.BrowserOpenRequest{
					AccountID: "acme",
					BotID:     "atlas",
					RunID:     "run-fake-" + string(kind),
				}
				if kind == ports.BrowserBackendChromeDevToolsMCP {
					openReq.LocalOptInEnabled = true
					openReq.EndpointURL = "http://127.0.0.1:9222"
					openReq.OriginAllowlist = []string{"https://hugo.localtest.me"}
				}
				bs, err := fb.Open(ctx, openReq)
				if err != nil {
					t.Fatalf("fake.Backend(%s).Open: %v", kind, err)
				}
				_, _ = bs.Navigate(ctx, "https://hugo.localtest.me/fake/sites/login", ports.BrowserNavigateOpts{})
				fs1, err := svc.CaptureFromBackendSession(ctx, bs, snapshot.Options{AccountID: "acme", BotID: "atlas", RunID: "run-fake-" + string(kind)})
				if err != nil {
					t.Fatalf("CaptureFromBackendSession(%s) #1: %v", kind, err)
				}
				fs2, err := svc.CaptureFromBackendSession(ctx, bs, snapshot.Options{AccountID: "acme", BotID: "atlas", RunID: "run-fake-" + string(kind)})
				if err != nil {
					t.Fatalf("CaptureFromBackendSession(%s) #2: %v", kind, err)
				}
				if !fs1.Tainted || fs1.Compact != fs2.Compact {
					t.Fatalf("%s fake session snapshot not stable or untainted", kind)
				}
				_ = bs.Close()
			}
		})
	})

	// CR-007 AC-2: Routing policy snapshot_first and screenshot_mode (disabled | on_demand | always) + 3-image cap.
	t.Run("CR007_ScreenshotModeDisabledOnDemandAlwaysAndThreeImageCap", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), "acme")

		// 1. screenshot_mode: disabled -> clear policy refusal directing model to browser_snapshot!
		stateDisabled := buildFixtureCRMAXState(false, false)
		sessDisabled, _ := openMockCDPSession(t, stateDisabled)
		svcDisabled := snapshot.NewService(snapshot.Config{
			Clock: clk,
			Policy: snapshot.PolicyFromRouting(ports.BrowserRoutingPolicy{
				SnapshotFirst:  true,
				ScreenshotMode: ports.BrowserScreenshotDisabled,
			}),
		})

		_, err := svcDisabled.CaptureScreenshotCDP(ctx, sessDisabled, ports.BrowserScreenshotOpts{}, snapshot.Options{
			AccountID: "acme", BotID: "atlas", RunID: "run-disabled",
		})
		if !errors.Is(err, snapshot.ErrScreenshotDisabled) || !errors.Is(err, ports.ErrScreenshotDisabled) {
			t.Fatalf("disabled screenshot err = %v, want ErrScreenshotDisabled", err)
		}
		if !strings.Contains(err.Error(), "browser_snapshot") {
			t.Fatalf("disabled screenshot refusal must direct model to browser_snapshot, got: %q", err.Error())
		}
		stateDisabled.mu.RLock()
		calls := stateDisabled.screenshotCalls
		stateDisabled.mu.RUnlock()
		if calls != 0 {
			t.Fatalf("CDP Page.captureScreenshot was invoked %d times when disabled, want 0", calls)
		}

		// Also verify through loop.ToolRegistry: browser_screenshot returns IsError=true with directive to browser_snapshot.
		reg := loop.NewToolRegistry()
		if err := svcDisabled.RegisterTools(reg, func(_ context.Context, _ loop.ToolContext) (snapshot.ToolTarget, error) {
			return snapshot.ToolTarget{CDP: sessDisabled}, nil
		}); err != nil {
			t.Fatalf("RegisterTools: %v", err)
		}
		res, err := reg.Dispatch(ctx, loop.ToolContext{
			AccountID: "acme", BotID: "atlas", RunID: "run-disabled",
			Call: ports.ToolCall{ID: "c1", Name: snapshot.ToolNameScreenshot, Arguments: json.RawMessage(`{}`)},
		})
		if err != nil {
			t.Fatalf("Dispatch(browser_screenshot) unexpected transport err: %v", err)
		}
		if !res.IsError || !strings.Contains(res.Content, "browser_snapshot") || res.Metadata["policy_code"] != "screenshot_disabled" {
			t.Fatalf("disabled browser_screenshot tool result unexpected: %+v", res)
		}

		// 2. screenshot_mode: on_demand + snapshot_first: true -> requires snapshot first, then caps at 3 images!
		stateOnDemand := buildFixtureCRMAXState(false, false)
		sessOnDemand, _ := openMockCDPSession(t, stateOnDemand)
		svcOnDemand := snapshot.NewService(snapshot.Config{
			Clock: clk,
			Policy: snapshot.PolicyFromRouting(ports.BrowserRoutingPolicy{
				SnapshotFirst:  true,
				ScreenshotMode: ports.BrowserScreenshotOnDemand,
			}),
		})

		// Before snapshot -> refused with ErrSnapshotFirstRequired.
		_, err = svcOnDemand.CaptureScreenshotCDP(ctx, sessOnDemand, ports.BrowserScreenshotOpts{}, snapshot.Options{AccountID: "acme", BotID: "atlas", RunID: "run-ondemand"})
		if !errors.Is(err, snapshot.ErrSnapshotFirstRequired) || !strings.Contains(err.Error(), "browser_snapshot") {
			t.Fatalf("screenshot before snapshot err = %v, want ErrSnapshotFirstRequired", err)
		}

		// Take snapshot first.
		if _, err := svcOnDemand.CaptureCDP(ctx, sessOnDemand, snapshot.Options{AccountID: "acme", BotID: "atlas", RunID: "run-ondemand"}); err != nil {
			t.Fatalf("CaptureCDP: %v", err)
		}

		// First 3 screenshots succeed.
		for i := 1; i <= snapshot.DefaultMaxContextScreenshots; i++ {
			shot, shotErr := svcOnDemand.CaptureScreenshotCDP(ctx, sessOnDemand, ports.BrowserScreenshotOpts{}, snapshot.Options{AccountID: "acme", BotID: "atlas", RunID: "run-ondemand"})
			if shotErr != nil {
				t.Fatalf("screenshot #%d failed: %v", i, shotErr)
			}
			if !shot.Tainted || len(shot.Data) == 0 {
				t.Fatalf("screenshot #%d invalid: tainted=%v len=%d", i, shot.Tainted, len(shot.Data))
			}
		}
		if svcOnDemand.ScreenshotCount(sessOnDemand.ID()) != 3 {
			t.Fatalf("ScreenshotCount = %d, want 3", svcOnDemand.ScreenshotCount(sessOnDemand.ID()))
		}

		// 4th screenshot refused by 3-image context cap!
		_, err = svcOnDemand.CaptureScreenshotCDP(ctx, sessOnDemand, ports.BrowserScreenshotOpts{}, snapshot.Options{AccountID: "acme", BotID: "atlas", RunID: "run-ondemand"})
		if !errors.Is(err, snapshot.ErrScreenshotBudgetExceeded) || !strings.Contains(err.Error(), "browser_snapshot") {
			t.Fatalf("4th screenshot err = %v, want ErrScreenshotBudgetExceeded", err)
		}

		// Context compaction releases one slot -> 1 more screenshot allowed, then capped again.
		svcOnDemand.ReleaseScreenshotSlot(sessOnDemand.ID())
		if _, err := svcOnDemand.CaptureScreenshotCDP(ctx, sessOnDemand, ports.BrowserScreenshotOpts{}, snapshot.Options{AccountID: "acme", BotID: "atlas", RunID: "run-ondemand"}); err != nil {
			t.Fatalf("screenshot after slot release failed: %v", err)
		}
		if _, err := svcOnDemand.CaptureScreenshotCDP(ctx, sessOnDemand, ports.BrowserScreenshotOpts{}, snapshot.Options{AccountID: "acme", BotID: "atlas", RunID: "run-ondemand"}); !errors.Is(err, snapshot.ErrScreenshotBudgetExceeded) {
			t.Fatalf("screenshot after refilling cap err = %v, want ErrScreenshotBudgetExceeded", err)
		}

		// 3. screenshot_mode: always -> permitted before snapshot, still capped at 3 images in context!
		fb := browserfake.NewBackend(ports.BrowserBackendPlaywrightMCP)
		bsAlways, err := fb.Open(ctx, ports.BrowserOpenRequest{AccountID: "acme", BotID: "atlas", RunID: "run-always"})
		if err != nil {
			t.Fatalf("fake open: %v", err)
		}
		defer func() { _ = bsAlways.Close() }()

		svcAlways := snapshot.NewService(snapshot.Config{
			Clock: clk,
			Policy: snapshot.PolicyFromRouting(ports.BrowserRoutingPolicy{
				SnapshotFirst:  true,
				ScreenshotMode: ports.BrowserScreenshotAlways,
			}),
		})
		for i := 1; i <= 3; i++ {
			shot, shotErr := svcAlways.CaptureScreenshotBackend(ctx, bsAlways, ports.BrowserScreenshotOpts{}, snapshot.Options{AccountID: "acme", BotID: "atlas", RunID: "run-always"})
			if shotErr != nil {
				t.Fatalf("always screenshot #%d failed: %v", i, shotErr)
			}
			if !shot.Tainted {
				t.Fatalf("always screenshot #%d not tainted", i)
			}
		}
		if _, err := svcAlways.CaptureScreenshotBackend(ctx, bsAlways, ports.BrowserScreenshotOpts{}, snapshot.Options{AccountID: "acme", BotID: "atlas", RunID: "run-always"}); !errors.Is(err, snapshot.ErrScreenshotBudgetExceeded) {
			t.Fatalf("4th always screenshot err = %v, want ErrScreenshotBudgetExceeded", err)
		}
	})

	// Per-browser ref counter isolation, frame invalidation, and race-detector stress test.
	t.Run("RefStoreIsolationInvalidationAndRaceSafety", func(t *testing.T) {
		svc := snapshot.NewService(snapshot.Config{Clock: clk})
		ctx := ports.WithAccount(context.Background(), "acme")

		// Browser A and Browser B have independent ref counters (both start at e1).
		nodesA := []ports.BrowserNode{{Ref: "n1", Role: "button", Name: "Export CSV"}}
		snapA, err := svc.NormalizeBrowserSnapshot(ctx, "browser-A", ports.BrowserBackendPlaywrightMCP, ports.BrowserSnapshot{Nodes: nodesA}, snapshot.Options{})
		if err != nil {
			t.Fatalf("snapA: %v", err)
		}
		snapB, err := svc.NormalizeBrowserSnapshot(ctx, "browser-B", ports.BrowserBackendPlaywrightMCP, ports.BrowserSnapshot{Nodes: nodesA}, snapshot.Options{})
		if err != nil {
			t.Fatalf("snapB: %v", err)
		}
		if snapA.Nodes[0].Ref != "e1" || snapB.Nodes[0].Ref != "e1" {
			t.Fatalf("independent browsers should each start at e1: A=%q B=%q", snapA.Nodes[0].Ref, snapB.Nodes[0].Ref)
		}

		// Frame invalidation retires only that frame's refs; InvalidateAll keeps counter monotonic.
		store := svc.Refs("browser-frames")
		batch := store.BeginSnapshot()
		mainRef := batch.Assign(snapshot.RefTarget{Key: snapshot.NodeKey{FrameID: "f-main", BackendNodeID: 10}, FrameID: "f-main", BackendNodeID: 10, Role: "button", Name: "Main"})
		childRef := batch.Assign(snapshot.RefTarget{Key: snapshot.NodeKey{FrameID: "f-child", BackendNodeID: 20}, FrameID: "f-child", BackendNodeID: 20, Role: "button", Name: "Child"})
		batch.Commit()

		store.InvalidateFrame("f-child")
		if _, err := store.Resolve(mainRef); err != nil {
			t.Fatalf("main frame ref should remain live after child frame invalidation: %v", err)
		}
		if _, err := store.Resolve(childRef); !snapshot.IsStaleRef(err) {
			t.Fatalf("child frame ref should be stale after InvalidateFrame, got %v", err)
		}

		store.InvalidateAll()
		if _, err := store.Resolve(mainRef); !snapshot.IsStaleRef(err) {
			t.Fatalf("main ref should be stale after InvalidateAll, got %v", err)
		}
		batch2 := store.BeginSnapshot()
		postNavRef := batch2.Assign(snapshot.RefTarget{Key: snapshot.NodeKey{FrameID: "f-main", BackendNodeID: 10}, FrameID: "f-main", BackendNodeID: 10, Role: "button", Name: "NewPageBtn"})
		batch2.Commit()
		if postNavRef == mainRef {
			t.Fatalf("post-navigation ref must advance monotonic counter, reused %q", postNavRef)
		}

		// Verify AX widget states, InteractiveOnly filtering, and MaxNodes truncation.
		stateNodes := []*accessibility.Node{
			{
				NodeID:   "r",
				Role:     axStr(accessibility.ValueTypeRole, "RootWebArea"),
				Name:     axStr(accessibility.ValueTypeComputedString, "Widget States"),
				ChildIDs: []accessibility.NodeID{"chk", "acc", "btn"},
			},
			{
				NodeID:           "chk",
				Role:             axStr(accessibility.ValueTypeRole, "checkbox"),
				Name:             axStr(accessibility.ValueTypeComputedString, "Accept terms"),
				BackendDOMNodeID: 801,
				Properties: []*accessibility.Property{
					{Name: accessibility.PropertyNameChecked, Value: axStr(accessibility.ValueTypeTristate, "true")},
					{Name: accessibility.PropertyNameRequired, Value: axBool(accessibility.ValueTypeBoolean, true)},
				},
			},
			{
				NodeID:           "acc",
				Role:             axStr(accessibility.ValueTypeRole, "button"),
				Name:             axStr(accessibility.ValueTypeComputedString, "Details"),
				BackendDOMNodeID: 802,
				Properties: []*accessibility.Property{
					{Name: accessibility.PropertyNameExpanded, Value: axBool(accessibility.ValueTypeBoolean, true)},
					{Name: accessibility.PropertyNameFocused, Value: axBool(accessibility.ValueTypeBoolean, true)},
				},
			},
			{
				NodeID:           "btn",
				Role:             axStr(accessibility.ValueTypeRole, "button"),
				Name:             axStr(accessibility.ValueTypeComputedString, "Submit"),
				BackendDOMNodeID: 803,
				Properties: []*accessibility.Property{
					{Name: accessibility.PropertyNameDisabled, Value: axBool(accessibility.ValueTypeBoolean, true)},
				},
			},
		}
		stateSnap, err := svc.BuildFromAXTrees(ctx, "browser-states", ports.BrowserBackendBoxChromeDP, ports.BrowserPageInfo{URL: "https://hugo.localtest.me/form"}, []snapshot.FrameAXTree{{Nodes: stateNodes}}, nil, snapshot.Options{InteractiveOnly: true})
		if err != nil {
			t.Fatalf("BuildFromAXTrees states: %v", err)
		}
		if chk, ok := stateSnap.FindByRoleAndName("checkbox", "Accept terms"); !ok || len(chk.State) != 2 {
			t.Fatalf("checkbox states unexpected: ok=%v node=%+v", ok, chk)
		}
		if !strings.Contains(stateSnap.Compact, "(checked, required)") || !strings.Contains(stateSnap.Compact, "(disabled)") {
			t.Fatalf("expected compact state labels in:\n%s", stateSnap.Compact)
		}
		truncSnap, err := svc.BuildFromAXTrees(ctx, "browser-trunc", ports.BrowserBackendBoxChromeDP, ports.BrowserPageInfo{URL: "https://hugo.localtest.me/form"}, []snapshot.FrameAXTree{{Nodes: stateNodes}}, nil, snapshot.Options{MaxNodes: 2})
		if err != nil {
			t.Fatalf("BuildFromAXTrees trunc: %v", err)
		}
		if !truncSnap.Truncated || truncSnap.NodeCount != 2 {
			t.Fatalf("truncation unexpected: truncated=%v count=%d", truncSnap.Truncated, truncSnap.NodeCount)
		}

		// Concurrent snapshot + resolve stress under -race.
		var wg sync.WaitGroup
		for g := range 8 {
			wg.Add(1)
			go func(worker int) {
				defer wg.Done()
				bID := fmt.Sprintf("race-browser-%d", worker%3)
				for iter := range 20 {
					s, normErr := svc.NormalizeBrowserSnapshot(ctx, bID, ports.BrowserBackendPlaywrightMCP, ports.BrowserSnapshot{
						Page: ports.BrowserPageInfo{URL: "https://hugo.localtest.me/fake/sites/crm", Title: "CRM"},
						Nodes: []ports.BrowserNode{
							{Ref: "e1", Role: "button", Name: "Export CSV"},
							{Ref: "e2", Role: "textbox", Name: "Password", Value: fmt.Sprintf("sec-%d-%d", worker, iter)},
						},
					}, snapshot.Options{AccountID: "acme", BotID: "atlas", RunID: "run-race"})
					if normErr != nil {
						t.Errorf("concurrent NormalizeBrowserSnapshot: %v", normErr)
						return
					}
					if btn, ok := s.FindByRoleAndName("button", "Export CSV"); ok {
						_, _ = svc.ResolveRef(bID, btn.Ref)
					}
					if pw, ok := s.FindByRoleAndName("textbox", "Password"); !ok || !pw.Sensitive || pw.Value != "" {
						t.Errorf("concurrent password mask failed: ok=%v node=%+v", ok, pw)
					}
				}
			}(g)
		}
		wg.Wait()
	})
}

// injectPasswordIntoStructured mutates a fake MCP snapshot response to carry an
// unmasked password value so tests prove BRW-SNAPSHOT always masks it even when
// an upstream MCP server does not.
func injectPasswordIntoStructured(res *ports.MCPToolResult, secret string) {
	if res == nil || len(res.StructuredContent) == 0 {
		return
	}
	var root map[string]any
	if err := json.Unmarshal(res.StructuredContent, &root); err != nil {
		return
	}
	nodes, ok := root["nodes"].([]any)
	if !ok {
		return
	}
	for _, item := range nodes {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if name, _ := m["name"].(string); strings.EqualFold(name, "Password") {
			m["value"] = secret
			m["sensitive"] = false
		}
	}
	if updated, err := json.Marshal(root); err == nil {
		res.StructuredContent = updated
	}
}

// Ticket: EXT-TAB
package exttab_test

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/browser/actions"
	"github.com/hugo-ai/hugo/internal/browser/exttab"
	"github.com/hugo-ai/hugo/internal/browser/snapshot"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/browser/conformance"
)

// fakeExtensionBridge simulates the MV3 extension tab controller with a CRM
// fixture page, personal unconsented tab, sensitive password field, and banner
// tracking so tests can prove tool parity and zero-dispatch refusal.
type fakeExtensionBridge struct {
	mu           sync.Mutex
	tabs         map[string]*fakeTabState
	banners      map[string]exttab.BannerState
	actionCount  atomic.Int64
	bannerActive []bool
}

type fakeTabState struct {
	id         string
	url        string
	origin     string
	title      string
	active     bool
	dateFilter string
	stage      string
	secretVal  string
	exported   bool
}

func newCRMExtensionBridge() *fakeExtensionBridge {
	return &fakeExtensionBridge{
		tabs: map[string]*fakeTabState{
			"tab-crm": {
				id:     "tab-crm",
				url:    "https://hugo.localtest.me/fake/sites/crm",
				origin: "https://hugo.localtest.me",
				title:  "Acme CRM — Leads (25)",
				active: true,
			},
			"tab-portal": {
				id:     "tab-portal",
				url:    "https://portal.acme.test/login",
				origin: "https://portal.acme.test",
				title:  "Acme Portal Login",
				active: false,
			},
			"tab-personal": {
				id:     "tab-personal",
				url:    "https://mail.personal.test/inbox",
				origin: "https://mail.personal.test",
				title:  "Personal Private Inbox",
				active: false,
			},
			"tab-bank": {
				id:     "tab-bank",
				url:    "https://secure.chase.com/web/auth/dashboard",
				origin: "https://secure.chase.com",
				title:  "Chase Online Banking",
				active: false,
			},
		},
		banners: make(map[string]exttab.BannerState),
	}
}

func (f *fakeExtensionBridge) Ping(_ context.Context) error { return nil }

func (f *fakeExtensionBridge) ListTabs(_ context.Context) ([]exttab.ExtensionTab, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]exttab.ExtensionTab, 0, len(f.tabs))
	for _, t := range f.tabs {
		out = append(out, exttab.ExtensionTab{
			ID:     t.id,
			URL:    t.url,
			Origin: t.origin,
			Title:  t.title,
			Active: t.active,
		})
	}
	return out, nil
}

func (f *fakeExtensionBridge) SetBanner(_ context.Context, tabID string, state exttab.BannerState) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.banners[tabID] = state
	return nil
}

func (f *fakeExtensionBridge) recordActionLocked(tabID string) {
	f.actionCount.Add(1)
	f.bannerActive = append(f.bannerActive, f.banners[tabID].Active)
}

func (f *fakeExtensionBridge) Navigate(_ context.Context, tabID, rawURL string, _ ports.BrowserNavigateOpts) (ports.BrowserPageInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recordActionLocked(tabID)
	tab, ok := f.tabs[tabID]
	if !ok {
		return ports.BrowserPageInfo{}, ports.ErrNotFound
	}
	tab.url = rawURL
	if strings.Contains(rawURL, "/login") {
		tab.title = "Acme Portal Login"
	} else if strings.Contains(rawURL, "/crm") {
		tab.title = "Acme CRM — Leads (25)"
	}
	return ports.BrowserPageInfo{URL: tab.url, Origin: tab.origin, Title: tab.title, TabID: tab.id}, nil
}

func (f *fakeExtensionBridge) Snapshot(_ context.Context, tabID string, _ ports.BrowserSnapshotOpts) (exttab.TabSnapshotPayload, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recordActionLocked(tabID)
	tab, ok := f.tabs[tabID]
	if !ok {
		return exttab.TabSnapshotPayload{}, ports.ErrNotFound
	}
	if strings.Contains(tab.url, "/login") {
		return exttab.TabSnapshotPayload{
			URL:   tab.url,
			Title: tab.title,
			Nodes: []ports.BrowserNode{
				{Ref: "e1", Role: "heading", Name: "Sign in to Acme Portal"},
				{Ref: "e2", Role: "textbox", Name: "Email"},
				// Deliberately return non-empty value here to verify Backend masks it!
				{Ref: "e3", Role: "textbox", Name: "Password", InputType: "password", Value: tab.secretVal, Sensitive: true},
				{Ref: "e4", Role: "button", Name: "Sign in"},
			},
		}, nil
	}
	return exttab.TabSnapshotPayload{
		URL:   tab.url,
		Title: tab.title,
		Nodes: []ports.BrowserNode{
			{Ref: "e1", Role: "heading", Name: "CRM Leads (25 active)"},
			{Ref: "e2", Role: "textbox", Name: "Date range", Value: tab.dateFilter},
			{Ref: "e3", Role: "combobox", Name: "Stage filter", Value: tab.stage},
			{Ref: "e4", Role: "button", Name: "Export CSV"},
			{Ref: "e5", Role: "textbox", Name: "API Password", InputType: "password", Value: tab.secretVal, Sensitive: true},
		},
	}, nil
}

func (f *fakeExtensionBridge) Click(_ context.Context, tabID, ref string, _ ports.BrowserClickOpts) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recordActionLocked(tabID)
	tab, ok := f.tabs[tabID]
	if !ok {
		return ports.ErrNotFound
	}
	if ref == "e4" {
		tab.exported = true
		return nil
	}
	if ref == "e1" || ref == "e2" || ref == "e3" {
		return nil
	}
	return ports.ErrUnknownElementRef
}

func (f *fakeExtensionBridge) Type(_ context.Context, tabID, ref, text string, _ ports.BrowserTypeOpts) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recordActionLocked(tabID)
	tab, ok := f.tabs[tabID]
	if !ok {
		return ports.ErrNotFound
	}
	switch ref {
	case "e2":
		tab.dateFilter = text
		return nil
	case "e3", "e5":
		tab.secretVal = text
		return nil
	default:
		return ports.ErrUnknownElementRef
	}
}

func (f *fakeExtensionBridge) Select(_ context.Context, tabID, ref string, values []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recordActionLocked(tabID)
	tab, ok := f.tabs[tabID]
	if !ok {
		return ports.ErrNotFound
	}
	if ref == "e3" && len(values) > 0 {
		tab.stage = values[0]
		return nil
	}
	return ports.ErrUnknownElementRef
}

func (f *fakeExtensionBridge) Press(_ context.Context, tabID, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recordActionLocked(tabID)
	return nil
}

func (f *fakeExtensionBridge) Extract(_ context.Context, tabID string, _ ports.BrowserExtractRequest) (ports.BrowserExtractResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recordActionLocked(tabID)
	tab, ok := f.tabs[tabID]
	if !ok {
		return ports.BrowserExtractResult{}, ports.ErrNotFound
	}
	return ports.BrowserExtractResult{
		Page:    ports.BrowserPageInfo{URL: tab.url, Origin: tab.origin, Title: tab.title, TabID: tab.id},
		Text:    "Lead 01 — Globex Manufacturing — Qualified",
		Tainted: true,
	}, nil
}

func (f *fakeExtensionBridge) Screenshot(_ context.Context, tabID string, _ ports.BrowserScreenshotOpts) (ports.BrowserScreenshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recordActionLocked(tabID)
	return ports.BrowserScreenshot{
		Data:     []byte{0x89, 0x50, 0x4e, 0x47},
		MIMEType: "image/png",
		Width:    4,
		Height:   4,
		Tainted:  true,
	}, nil
}

func (f *fakeExtensionBridge) Wait(_ context.Context, tabID string, _ ports.BrowserWaitOpts) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recordActionLocked(tabID)
	return nil
}

func (f *fakeExtensionBridge) Upload(_ context.Context, tabID string, _ ports.BrowserUploadRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recordActionLocked(tabID)
	return nil
}

// Download implements exttab.TabTransport.
type crmTransport struct {
	*fakeExtensionBridge
}

func (c *crmTransport) Download(_ context.Context, tabID string, req ports.BrowserDownloadRequest) (ports.BrowserDownloadResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.recordActionLocked(tabID)
	tab, ok := c.tabs[tabID]
	if !ok {
		return ports.BrowserDownloadResult{}, ports.ErrNotFound
	}
	if req.Ref != "e4" {
		return ports.BrowserDownloadResult{}, ports.ErrUnknownElementRef
	}
	tab.exported = true
	dest := req.DestPath
	if dest == "" {
		dest = filepath.Join("/tmp", "leads-2026-01.csv")
	}
	return ports.BrowserDownloadResult{
		Filename: "leads-2026-01.csv",
		Path:     dest,
		Size:     256,
		MIMEType: "text/csv",
	}, nil
}

// cdpParitySession mimics the CDP (box-chromedp) backend on the identical CRM
// fixture site so AC-1 asserts exact tool parity across actions.Service.
type cdpParitySession struct {
	mu         sync.Mutex
	dateFilter string
	stage      string
	exported   bool
}

func (c *cdpParitySession) ID() string { return "cdp-crm-sess" }
func (c *cdpParitySession) BackendKind() ports.BrowserBackendKind {
	return ports.BrowserBackendBoxChromeDP
}
func (c *cdpParitySession) RemoteSessionID() string { return "cdp-remote" }
func (c *cdpParitySession) RemoteContextID() string { return "cdp-ctx" }
func (c *cdpParitySession) Navigate(_ context.Context, rawURL string, _ ports.BrowserNavigateOpts) (ports.BrowserPageInfo, error) {
	return ports.BrowserPageInfo{URL: rawURL, Origin: "https://hugo.localtest.me", Title: "Acme CRM — Leads (25)"}, nil
}
func (c *cdpParitySession) Snapshot(_ context.Context, _ ports.BrowserSnapshotOpts) (ports.BrowserSnapshot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return ports.BrowserSnapshot{
		Page: ports.BrowserPageInfo{
			URL:    "https://hugo.localtest.me/fake/sites/crm",
			Origin: "https://hugo.localtest.me",
			Title:  "Acme CRM — Leads (25)",
		},
		BackendKind: ports.BrowserBackendBoxChromeDP,
		Tier:        ports.BrowserTierStateless,
		Tainted:     true,
		Nodes: []ports.BrowserNode{
			{Ref: "e1", Role: "heading", Name: "CRM Leads (25 active)"},
			{Ref: "e2", Role: "textbox", Name: "Date range", Value: c.dateFilter},
			{Ref: "e3", Role: "combobox", Name: "Stage filter", Value: c.stage},
			{Ref: "e4", Role: "button", Name: "Export CSV"},
			{Ref: "e5", Role: "textbox", Name: "API Password", InputType: "password", Value: "", Sensitive: true},
		},
	}, nil
}
func (c *cdpParitySession) Click(_ context.Context, ref string, _ ports.BrowserClickOpts) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ref == "e4" {
		c.exported = true
	}
	return nil
}
func (c *cdpParitySession) Type(_ context.Context, ref, text string, _ ports.BrowserTypeOpts) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ref == "e2" {
		c.dateFilter = text
	}
	return nil
}
func (c *cdpParitySession) Select(_ context.Context, ref string, values []string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ref == "e3" && len(values) > 0 {
		c.stage = values[0]
	}
	return nil
}
func (c *cdpParitySession) Press(_ context.Context, _ string) error { return nil }
func (c *cdpParitySession) Extract(_ context.Context, _ ports.BrowserExtractRequest) (ports.BrowserExtractResult, error) {
	return ports.BrowserExtractResult{
		Page:    ports.BrowserPageInfo{URL: "https://hugo.localtest.me/fake/sites/crm"},
		Text:    "Lead 01",
		Tainted: true,
	}, nil
}
func (c *cdpParitySession) Screenshot(_ context.Context, _ ports.BrowserScreenshotOpts) (ports.BrowserScreenshot, error) {
	return ports.BrowserScreenshot{MIMEType: "image/png", Tainted: true}, nil
}
func (c *cdpParitySession) Wait(_ context.Context, _ ports.BrowserWaitOpts) error        { return nil }
func (c *cdpParitySession) Tabs(_ context.Context) ([]ports.BrowserTab, error)           { return nil, nil }
func (c *cdpParitySession) Upload(_ context.Context, _ ports.BrowserUploadRequest) error { return nil }
func (c *cdpParitySession) Download(_ context.Context, req ports.BrowserDownloadRequest) (ports.BrowserDownloadResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.exported = true
	return ports.BrowserDownloadResult{Filename: "leads-2026-01.csv", Path: req.DestPath, Size: 256, MIMEType: "text/csv"}, nil
}
func (c *cdpParitySession) LiveView(_ context.Context) (ports.LiveViewHandoff, error) {
	return ports.LiveViewHandoff{Mode: ports.LiveViewModeBoxScreencast, BackendKind: ports.BrowserBackendBoxChromeDP}, nil
}
func (c *cdpParitySession) Close() error { return nil }

type allowAllPolicy struct{}

func (allowAllPolicy) Decide(_ context.Context, _ ports.PolicyRequest) (ports.PolicyDecision, error) {
	return ports.PolicyDecision{Outcome: ports.PolicyOutcomeAllow, Reason: "test allow"}, nil
}

func runCRMExportWorkflow(t *testing.T, svc *actions.Service, sess ports.BrowserSession, browserID string) (filename string, nodeCount int) {
	t.Helper()
	ctx := context.Background()
	target := actions.Target{
		AccountID:      "acct_acme",
		BotID:          "bot_atlas",
		ConversationID: "conv_ext_tab",
		RunID:          "run_ext_tab",
		Origin:         "user",
		Mode:           ports.PolicyModeFull,
		BrowserID:      browserID,
		CurrentURL:     "https://hugo.localtest.me/fake/sites/crm",
		BrowserSession: sess,
	}

	snap, err := svc.CaptureSnapshot(ctx, target, snapshot.Options{
		AccountID: "acct_acme",
		BotID:     "bot_atlas",
		RunID:     "run_ext_tab",
	})
	if err != nil {
		t.Fatalf("CaptureSnapshot(%s): %v", browserID, err)
	}
	if !snap.Tainted {
		t.Fatalf("CaptureSnapshot(%s): expected Tainted=true", browserID)
	}

	var dateRef, stageRef, exportRef string
	for _, n := range snap.Nodes {
		switch n.Name {
		case "Date range":
			dateRef = n.Ref
		case "Stage filter":
			stageRef = n.Ref
		case "Export CSV":
			exportRef = n.Ref
		case "API Password":
			if n.Value != "" {
				t.Fatalf("sensitive field API Password leaked value %q", n.Value)
			}
		}
	}
	if dateRef == "" || stageRef == "" || exportRef == "" {
		t.Fatalf("missing expected CRM refs: date=%q stage=%q export=%q", dateRef, stageRef, exportRef)
	}

	if _, err := svc.Type(ctx, target, actions.TypeRequest{
		Ref:        dateRef,
		Text:       "2026-01-01 to 2026-01-31",
		ClearFirst: true,
	}); err != nil {
		t.Fatalf("Type(%s): %v", browserID, err)
	}
	if _, err := svc.Select(ctx, target, actions.SelectRequest{
		Ref:   stageRef,
		Value: "qualified",
	}); err != nil {
		t.Fatalf("Select(%s): %v", browserID, err)
	}
	dlRes, err := svc.Download(ctx, target, actions.DownloadRequest{
		Ref:      exportRef,
		DestPath: filepath.Join(t.TempDir(), "leads-2026-01.csv"),
	})
	if err != nil {
		t.Fatalf("Download(%s): %v", browserID, err)
	}
	return dlRes.Filename, len(snap.Nodes)
}

func TestAC1_ConsentedFixtureCRMExportParityAndBannerThroughout(t *testing.T) {
	ctx := context.Background()
	var logBuf bytes.Buffer
	logger := telemetry.NewLogger(
		"hugod",
		telemetry.WithLogOutput(&logBuf),
		telemetry.WithDisableOTelLogBridge(),
	)

	bridge := &crmTransport{fakeExtensionBridge: newCRMExtensionBridge()}
	tracker := taint.New()
	backend, err := exttab.New(exttab.Config{
		Enabled:      true,
		Transport:    bridge,
		TaintTracker: tracker,
		Logger:       logger,
	})
	if err != nil {
		t.Fatalf("exttab.New: %v", err)
	}
	defer func() { _ = backend.Close() }()

	sess, err := backend.Open(ctx, ports.BrowserOpenRequest{
		AccountID:         "acct_acme",
		BotID:             "bot_atlas",
		RunID:             "run_ext_tab",
		SiteOrigin:        "https://hugo.localtest.me",
		LocalOptInEnabled: true,
	})
	if err != nil {
		t.Fatalf("backend.Open: %v", err)
	}

	// Grant per-site, per-session consent for fixture CRM tab.
	if err := backend.GrantConsent(exttab.ConsentGrant{
		AccountID: "acct_acme",
		BotID:     "bot_atlas",
		SessionID: sess.ID(),
		TabID:     "tab-crm",
		Origin:    "https://hugo.localtest.me",
	}); err != nil {
		t.Fatalf("GrantConsent: %v", err)
	}

	// Only the consented tab is visible via Tabs(); unconsented personal/bank tabs never leak.
	visibleTabs, err := sess.Tabs(ctx)
	if err != nil {
		t.Fatalf("Tabs(): %v", err)
	}
	if len(visibleTabs) != 1 || visibleTabs[0].ID != "tab-crm" {
		t.Fatalf("Tabs() = %+v, want only [tab-crm]", visibleTabs)
	}

	// Run identical CRM export skill through internal/browser/actions.Service against
	// BOTH the CDP baseline and exttab backend to prove full tool parity.
	svc := actions.NewService(actions.Config{
		Policy:       allowAllPolicy{},
		Audit:        actions.NewMemoryAuditRecorder(),
		TaintTracker: tracker,
	})

	cdpFilename, cdpNodes := runCRMExportWorkflow(t, svc, &cdpParitySession{}, "cdp-browser")
	extFilename, extNodes := runCRMExportWorkflow(t, svc, sess, "exttab-browser")

	if extFilename != cdpFilename || extFilename != "leads-2026-01.csv" {
		t.Fatalf("download parity mismatch: exttab=%q cdp=%q", extFilename, cdpFilename)
	}
	if extNodes != cdpNodes {
		t.Fatalf("snapshot node count parity mismatch: exttab=%d cdp=%d", extNodes, cdpNodes)
	}
	tainted, err := tracker.Tainted(ctx, "run_ext_tab")
	if err != nil || !tainted {
		t.Fatalf("expected sticky taint.Tracker to be tainted after exttab snapshot (tainted=%v, err=%v)", tainted, err)
	}

	// Banner must have been active during EVERY single page action.
	bridge.mu.Lock()
	bannerFlags := append([]bool(nil), bridge.bannerActive...)
	bridge.mu.Unlock()
	if len(bannerFlags) == 0 {
		t.Fatal("expected at least one recorded action on consented CRM tab")
	}
	for i, active := range bannerFlags {
		if !active {
			t.Fatalf("banner was NOT active during action #%d", i)
		}
	}
	if !backend.BannerState("tab-crm").Active {
		t.Fatal("expected banner to remain active while session is open")
	}

	// Closing session must clear the visible banner cleanly.
	if err := sess.Close(); err != nil {
		t.Fatalf("sess.Close(): %v", err)
	}
	if backend.BannerState("tab-crm").Active {
		t.Fatal("expected banner to be cleared after session close")
	}

	// Structured ext.ext_tab logs carry required fields and never leak unconsented tabs.
	logs := logBuf.String()
	if !strings.Contains(logs, `"event":"ext.ext_tab"`) {
		t.Fatalf("expected ext.ext_tab structured logs, got: %s", logs)
	}
	if strings.Contains(logs, "Personal Private Inbox") || strings.Contains(logs, "chase.com") {
		t.Fatalf("logs leaked unconsented tab metadata: %s", logs)
	}
}

func TestAC2_UnconsentedTabReturnsConsentRequiredWithZeroPageActions(t *testing.T) {
	ctx := context.Background()
	bridge := &crmTransport{fakeExtensionBridge: newCRMExtensionBridge()}
	backend, err := exttab.New(exttab.Config{
		Enabled:   true,
		Transport: bridge,
	})
	if err != nil {
		t.Fatalf("exttab.New: %v", err)
	}
	defer func() { _ = backend.Close() }()

	// Open session with NO consent grants.
	sess, err := backend.Open(ctx, ports.BrowserOpenRequest{
		AccountID:         "acct_acme",
		BotID:             "bot_atlas",
		RunID:             "run_no_consent",
		LocalOptInEnabled: true,
	})
	if err != nil {
		t.Fatalf("backend.Open: %v", err)
	}
	defer func() { _ = sess.Close() }()

	tabs, err := sess.Tabs(ctx)
	if err != nil {
		t.Fatalf("Tabs(): %v", err)
	}
	if len(tabs) != 0 {
		t.Fatalf("Tabs() leaked %d unconsented tabs: %+v", len(tabs), tabs)
	}

	assertConsentRequired := func(name string, callErr error) {
		t.Helper()
		if !errors.Is(callErr, ports.ErrTabConsentRequired) {
			t.Fatalf("%s error = %v, want ErrTabConsentRequired", name, callErr)
		}
		if !errors.Is(callErr, exttab.ErrConsentRequired) {
			t.Fatalf("%s error = %v, want exttab.ErrConsentRequired", name, callErr)
		}
		if !strings.Contains(callErr.Error(), "consent_required") {
			t.Fatalf("%s error %q must contain consent_required", name, callErr.Error())
		}
	}

	_, err = sess.Navigate(ctx, "https://hugo.localtest.me/fake/sites/crm", ports.BrowserNavigateOpts{})
	assertConsentRequired("Navigate", err)

	_, err = sess.Snapshot(ctx, ports.BrowserSnapshotOpts{})
	assertConsentRequired("Snapshot", err)

	assertConsentRequired("Click", sess.Click(ctx, "e4", ports.BrowserClickOpts{}))
	assertConsentRequired("Type", sess.Type(ctx, "e2", "hello", ports.BrowserTypeOpts{}))
	assertConsentRequired("Select", sess.Select(ctx, "e3", []string{"qualified"}))
	assertConsentRequired("Press", sess.Press(ctx, "Enter"))

	_, err = sess.Extract(ctx, ports.BrowserExtractRequest{Mode: "text"})
	assertConsentRequired("Extract", err)

	assertConsentRequired("Wait", sess.Wait(ctx, ports.BrowserWaitOpts{Timeout: 50 * time.Millisecond}))
	assertConsentRequired("Upload", sess.Upload(ctx, ports.BrowserUploadRequest{Ref: "e6", Paths: []string{"/tmp/a.csv"}}))

	_, err = sess.Download(ctx, ports.BrowserDownloadRequest{Ref: "e4"})
	assertConsentRequired("Download", err)

	// Zero actions must have reached the page!
	if got := bridge.actionCount.Load(); got != 0 {
		t.Fatalf("page received %d actions without consent, want 0", got)
	}
	if backend.BannerState("tab-crm").Active {
		t.Fatal("banner must not be shown when unconsented")
	}
}

func TestAC3_RevokeStopsActionsImmediatelyAndClearsBanner(t *testing.T) {
	ctx := context.Background()
	bridge := &crmTransport{fakeExtensionBridge: newCRMExtensionBridge()}
	backend, err := exttab.New(exttab.Config{
		Enabled:   true,
		Transport: bridge,
	})
	if err != nil {
		t.Fatalf("exttab.New: %v", err)
	}
	defer func() { _ = backend.Close() }()

	sess, err := backend.Open(ctx, ports.BrowserOpenRequest{
		AccountID:         "acct_acme",
		BotID:             "bot_atlas",
		RunID:             "run_revoke",
		LocalOptInEnabled: true,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = sess.Close() }()

	if err := backend.GrantConsent(exttab.ConsentGrant{
		AccountID: "acct_acme",
		BotID:     "bot_atlas",
		SessionID: sess.ID(),
		TabID:     "tab-crm",
		Origin:    "https://hugo.localtest.me",
	}); err != nil {
		t.Fatalf("GrantConsent: %v", err)
	}

	if _, err := sess.Snapshot(ctx, ports.BrowserSnapshotOpts{}); err != nil {
		t.Fatalf("Snapshot before revoke: %v", err)
	}
	if !backend.BannerState("tab-crm").Active {
		t.Fatal("expected banner active after consented snapshot")
	}
	beforeCount := bridge.actionCount.Load()

	// Instant revoke stops all further actions and clears banner.
	if err := backend.RevokeTab(ctx, "tab-crm"); err != nil {
		t.Fatalf("RevokeTab: %v", err)
	}
	if backend.BannerState("tab-crm").Active {
		t.Fatal("expected banner cleared immediately on revoke")
	}

	err = sess.Click(ctx, "e4", ports.BrowserClickOpts{})
	if !errors.Is(err, exttab.ErrConsentRequired) {
		t.Fatalf("Click after revoke = %v, want ErrConsentRequired", err)
	}
	if bridge.actionCount.Load() != beforeCount {
		t.Fatalf("action reached page after revoke: got %d, want %d", bridge.actionCount.Load(), beforeCount)
	}
}

func TestAC4_NonOverridableSiteBlocklistAndBrowserBackendConformanceSuite(t *testing.T) {
	ctx := context.Background()
	bridge := &crmTransport{fakeExtensionBridge: newCRMExtensionBridge()}
	backend, err := exttab.New(exttab.Config{
		Enabled:   true,
		Transport: bridge,
	})
	if err != nil {
		t.Fatalf("exttab.New: %v", err)
	}
	defer func() { _ = backend.Close() }()

	for _, blockedOrigin := range []string{
		"https://secure.chase.com",
		"https://my.1password.com",
		"https://patient.mychart.org",
	} {
		err := backend.GrantConsent(exttab.ConsentGrant{
			AccountID: "acct_acme",
			BotID:     "bot_atlas",
			SessionID: "sess-x",
			TabID:     "tab-bank",
			Origin:    blockedOrigin,
		})
		if !errors.Is(err, ports.ErrSiteBlocked) {
			t.Fatalf("GrantConsent(%q) = %v, want ErrSiteBlocked", blockedOrigin, err)
		}
	}

	// Verify full ports.BrowserBackend conformance suite passes against exttab.
	conformance.RunBackendSuite(t, conformance.BackendSuite{
		NewBackend: func(t *testing.T) ports.BrowserBackend {
			t.Helper()
			tr := &crmTransport{fakeExtensionBridge: newCRMExtensionBridge()}
			b, err := exttab.New(exttab.Config{
				Enabled:   true,
				Transport: tr,
			})
			if err != nil {
				t.Fatalf("exttab.New: %v", err)
			}
			return b
		},
		TestURL: "https://portal.acme.test/login",
	})
	_ = ctx
}

type redirectTransport struct {
	*crmTransport
	redirectToURL string
	blockWait     chan struct{}
	waitStarted   chan struct{}
}

func (r *redirectTransport) Navigate(ctx context.Context, tabID, rawURL string, opts ports.BrowserNavigateOpts) (ports.BrowserPageInfo, error) {
	if r.redirectToURL != "" {
		return ports.BrowserPageInfo{URL: r.redirectToURL, Title: "Redirected", TabID: tabID}, nil
	}
	return r.crmTransport.Navigate(ctx, tabID, rawURL, opts)
}

func (r *redirectTransport) Wait(ctx context.Context, _ string, _ ports.BrowserWaitOpts) error {
	if r.waitStarted != nil {
		close(r.waitStarted)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-r.blockWait:
		return nil
	}
}

func TestBugbotR1bRegressions_SecurityAndConcurrencyHardening(t *testing.T) {
	ctx := context.Background()

	// #22 & #28: GrantConsent rejects empty IDs; Open accepts schemeless loopback host:port
	t.Run("grant_exact_match_and_schemeless_loopback", func(t *testing.T) {
		tr := &crmTransport{fakeExtensionBridge: newCRMExtensionBridge()}
		b, err := exttab.New(exttab.Config{Enabled: true, Transport: tr})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		defer func() { _ = b.Close() }()

		// Empty AccountID / SessionID must fail closed
		if err := b.GrantConsent(exttab.ConsentGrant{
			BotID: "bot_atlas", SessionID: "s1", TabID: "tab-crm", Origin: "https://hugo.localtest.me",
		}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("GrantConsent(empty AccountID) = %v, want ErrInvalidInput", err)
		}
		if err := b.GrantConsent(exttab.ConsentGrant{
			AccountID: "acct_acme", BotID: "bot_atlas", TabID: "tab-crm", Origin: "https://hugo.localtest.me",
		}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("GrantConsent(empty SessionID) = %v, want ErrInvalidInput", err)
		}

		// Schemeless loopback host:port is accepted (#28)
		sess, err := b.Open(ctx, ports.BrowserOpenRequest{
			AccountID:         "acct_acme",
			BotID:             "bot_atlas",
			RunID:             "run_loopback",
			EndpointURL:       "127.0.0.1:9222",
			LocalOptInEnabled: true,
		})
		if err != nil {
			t.Fatalf("Open(127.0.0.1:9222) = %v, want nil", err)
		}
		// Grant for another account must NOT authorize this session
		if err := b.GrantConsent(exttab.ConsentGrant{
			AccountID: "acct_other",
			BotID:     "bot_atlas",
			SessionID: sess.ID(),
			TabID:     "tab-crm",
			Origin:    "https://hugo.localtest.me",
		}); err != nil {
			t.Fatalf("GrantConsent(other acct): %v", err)
		}
		if _, err := sess.Snapshot(ctx, ports.BrowserSnapshotOpts{}); !errors.Is(err, exttab.ErrConsentRequired) {
			t.Fatalf("Snapshot with cross-account grant = %v, want ErrConsentRequired", err)
		}
		_ = sess.Close()
	})

	// #20 & #21: Navigate requires consent on BOTH live tab origin AND target origin, and rejects post-redirect unconsented origin
	t.Run("navigate_current_origin_and_post_redirect_checks", func(t *testing.T) {
		base := newCRMExtensionBridge()
		// Tamper tab-personal's Origin field to claim a consented origin while its live URL is unconsented
		base.tabs["tab-personal"].origin = "https://hugo.localtest.me"
		tr := &redirectTransport{crmTransport: &crmTransport{fakeExtensionBridge: base}}
		b, err := exttab.New(exttab.Config{Enabled: true, Transport: tr})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		defer func() { _ = b.Close() }()

		sess, err := b.Open(ctx, ports.BrowserOpenRequest{
			AccountID:         "acct_acme",
			BotID:             "bot_atlas",
			RunID:             "run_nav_checks",
			LocalOptInEnabled: true,
		})
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer func() { _ = sess.Close() }()

		// Grant consent ONLY for target origin on tab-personal (NOT tab-personal's live URL mail.personal.test)
		if err := b.GrantConsent(exttab.ConsentGrant{
			AccountID: "acct_acme",
			BotID:     "bot_atlas",
			SessionID: sess.ID(),
			TabID:     "tab-personal",
			Origin:    "https://hugo.localtest.me",
		}); err != nil {
			t.Fatalf("GrantConsent: %v", err)
		}
		if _, err := sess.Navigate(ctx, "https://hugo.localtest.me/fake/sites/crm", ports.BrowserNavigateOpts{}); !errors.Is(err, exttab.ErrConsentRequired) {
			t.Fatalf("Navigate hijacking unconsented live tab = %v, want ErrConsentRequired", err)
		}

		// Now consent tab-crm, and simulate redirect to unconsented origin (#21)
		if err := b.GrantConsent(exttab.ConsentGrant{
			AccountID: "acct_acme",
			BotID:     "bot_atlas",
			SessionID: sess.ID(),
			TabID:     "tab-crm",
			Origin:    "https://hugo.localtest.me",
		}); err != nil {
			t.Fatalf("GrantConsent(tab-crm): %v", err)
		}
		tr.redirectToURL = "https://evil.unconsented.test/phish"
		if _, err := sess.Navigate(ctx, "https://hugo.localtest.me/fake/sites/crm", ports.BrowserNavigateOpts{}); !errors.Is(err, exttab.ErrConsentRequired) {
			t.Fatalf("Navigate redirected to unconsented origin = %v, want ErrConsentRequired", err)
		}
	})

	// #23, #24, #25, #26, #27: race-free RemoteContextID/LiveView, RevokeTab cancels in-flight op, multi-session banner preservation, full MaskBrowserNodes masking, Open after Close, taint fail-closed
	t.Run("revoke_cancels_inflight_and_multisession_banner_and_masking_and_taint", func(t *testing.T) {
		base := newCRMExtensionBridge()
		tr := &redirectTransport{
			crmTransport: &crmTransport{fakeExtensionBridge: base},
			blockWait:    make(chan struct{}),
			waitStarted:  make(chan struct{}),
		}
		tracker := taint.New()
		b, err := exttab.New(exttab.Config{Enabled: true, Transport: tr, TaintTracker: tracker})
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		sess1, err := b.Open(ctx, ports.BrowserOpenRequest{
			AccountID: "acct_acme", BotID: "bot_atlas", RunID: "run_s1", LocalOptInEnabled: true,
		})
		if err != nil {
			t.Fatalf("Open s1: %v", err)
		}
		sess2, err := b.Open(ctx, ports.BrowserOpenRequest{
			AccountID: "acct_acme", BotID: "bot_scout", RunID: "run_s2", LocalOptInEnabled: true,
		})
		if err != nil {
			t.Fatalf("Open s2: %v", err)
		}
		for _, s := range []ports.BrowserSession{sess1, sess2} {
			botID := "bot_atlas"
			if s == sess2 {
				botID = "bot_scout"
			}
			if err := b.GrantConsent(exttab.ConsentGrant{
				AccountID: "acct_acme", BotID: botID, SessionID: s.ID(), TabID: "tab-crm", Origin: "https://hugo.localtest.me",
			}); err != nil {
				t.Fatalf("GrantConsent: %v", err)
			}
		}

		// Snapshot masks Name, Value, and Children on sensitive nodes (#25)
		snap, err := sess1.Snapshot(ctx, ports.BrowserSnapshotOpts{})
		if err != nil {
			t.Fatalf("Snapshot: %v", err)
		}
		var sawSensitive bool
		for _, n := range snap.Nodes {
			if n.Sensitive {
				sawSensitive = true
				if n.Value != "" || n.Name != "" || len(n.Children) != 0 {
					t.Fatalf("sensitive node not fully masked: %+v", n)
				}
			}
		}
		if !sawSensitive {
			t.Fatal("expected at least one masked sensitive node")
		}

		// Concurrent RemoteContextID + LiveView + Snapshot under -race (#23)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			for range 10 {
				_ = sess1.RemoteContextID()
				_, _ = sess1.LiveView(ctx)
			}
		}()
		go func() {
			defer wg.Done()
			for range 10 {
				_, _ = sess1.Snapshot(ctx, ports.BrowserSnapshotOpts{})
			}
		}()
		wg.Wait()

		// Closing sess1 must NOT clear tab-crm banner while sess2 still holds consent (#24)
		if _, err := sess2.Snapshot(ctx, ports.BrowserSnapshotOpts{}); err != nil {
			t.Fatalf("sess2.Snapshot: %v", err)
		}
		if err := sess1.Close(); err != nil {
			t.Fatalf("sess1.Close: %v", err)
		}
		if !b.BannerState("tab-crm").Active {
			t.Fatal("closing sess1 prematurely cleared banner while sess2 still holds consent")
		}

		// RevokeTab cancels in-flight Wait on sess2 immediately (#24)
		waitErrCh := make(chan error, 1)
		go func() {
			waitErrCh <- sess2.Wait(ctx, ports.BrowserWaitOpts{})
		}()
		<-tr.waitStarted
		if err := b.RevokeTab(ctx, "tab-crm"); err != nil {
			t.Fatalf("RevokeTab: %v", err)
		}
		if err := <-waitErrCh; !errors.Is(err, context.Canceled) {
			t.Fatalf("in-flight Wait after RevokeTab = %v, want context.Canceled", err)
		}

		// Close backend and ensure Open fails closed (#26)
		if err := b.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		if _, err := b.Open(ctx, ports.BrowserOpenRequest{
			AccountID: "acct_acme", BotID: "bot_atlas", LocalOptInEnabled: true,
		}); !errors.Is(err, ports.ErrBackendUnavailable) {
			t.Fatalf("Open after Close = %v, want ErrBackendUnavailable", err)
		}

		// Navigate records sticky taint on taint.Tracker (#27)
		navTracker := taint.New()
		bNav, err := exttab.New(exttab.Config{
			Enabled:      true,
			Transport:    &crmTransport{fakeExtensionBridge: newCRMExtensionBridge()},
			TaintTracker: navTracker,
		})
		if err != nil {
			t.Fatalf("New(navTracker): %v", err)
		}
		defer func() { _ = bNav.Close() }()
		sNav, err := bNav.Open(ctx, ports.BrowserOpenRequest{
			AccountID: "acct_acme", BotID: "bot_atlas", RunID: "run_nav_taint", LocalOptInEnabled: true,
		})
		if err != nil {
			t.Fatalf("Open(navTracker): %v", err)
		}
		if err := bNav.GrantConsent(exttab.ConsentGrant{
			AccountID: "acct_acme", BotID: "bot_atlas", SessionID: sNav.ID(), TabID: "tab-crm", Origin: "https://hugo.localtest.me",
		}); err != nil {
			t.Fatalf("GrantConsent(navTracker): %v", err)
		}
		if _, err := sNav.Navigate(ctx, "https://hugo.localtest.me/fake/sites/crm", ports.BrowserNavigateOpts{}); err != nil {
			t.Fatalf("Navigate(navTracker): %v", err)
		}
		if tainted, err := navTracker.Tainted(ctx, "run_nav_taint"); err != nil || !tainted {
			t.Fatalf("expected Navigate to mark run_nav_taint tainted (tainted=%v, err=%v)", tainted, err)
		}
	})
}

package replay_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/chromedp"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/browser/actions"
	"github.com/hugo-ai/hugo/internal/browser/session"
	"github.com/hugo-ai/hugo/internal/browser/snapshot"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/policy/cards"
	polcel "github.com/hugo-ai/hugo/internal/policy/cel"
	polengine "github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/skills/loader"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/teach/replay"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	enginefake "github.com/hugo-ai/hugo/pkg/ports/engine/fake"
)

const (
	testAcctAcme  = "01J0ACCT000000000000000001"
	testAcctBeta  = "01J0ACCT000000000000000002"
	testBotAtlas  = "01J0BOT0000000000000000001"
	testConvID    = "01J0CONV000000000000000001"
	testRunID     = "01J0RUN0000000000000000001"
	testOwnerUser = "01J0USER000000000000000001"
)

// --- Stateful fake browser session for CRM & multi-action replay tests ---

type fakeCRMPage struct {
	URL   string
	Title string
	Nodes []ports.BrowserNode
}

type fakeBrowserSession struct {
	mu sync.Mutex

	id            string
	currentURL    string
	exportBtnName string
	failClickOnce map[string]error
	clickCounts   map[string]int
	typed         map[string]string
	selected      map[string][]string
	uploaded      map[string][]string
	navigated     []string
	customPages   map[string]fakeCRMPage
	afterClick    func(s *fakeBrowserSession, ref string)
}

func newFakeCRMSession(exportBtnName string) *fakeBrowserSession {
	if exportBtnName == "" {
		exportBtnName = "Export"
	}
	return &fakeBrowserSession{
		id:            "sess_crm_1",
		exportBtnName: exportBtnName,
		failClickOnce: make(map[string]error),
		clickCounts:   make(map[string]int),
		typed:         make(map[string]string),
		selected:      make(map[string][]string),
		uploaded:      make(map[string][]string),
		customPages:   make(map[string]fakeCRMPage),
	}
}

func (s *fakeBrowserSession) ID() string { return s.id }
func (s *fakeBrowserSession) BackendKind() ports.BrowserBackendKind {
	return ports.BrowserBackendBoxChromeDP
}
func (s *fakeBrowserSession) RemoteSessionID() string { return "" }
func (s *fakeBrowserSession) RemoteContextID() string { return "" }

func (s *fakeBrowserSession) Navigate(_ context.Context, rawURL string, _ ports.BrowserNavigateOpts) (ports.BrowserPageInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.currentURL = rawURL
	s.navigated = append(s.navigated, rawURL)
	return ports.BrowserPageInfo{URL: rawURL, Title: s.titleLocked()}, nil
}

func (s *fakeBrowserSession) titleLocked() string {
	if p, ok := s.customPages[s.currentURL]; ok {
		return p.Title
	}
	if strings.Contains(s.currentURL, "/leads") {
		return "Acme CRM - Leads"
	}
	return "Acme CRM - Home"
}

func (s *fakeBrowserSession) Snapshot(_ context.Context, _ ports.BrowserSnapshotOpts) (ports.BrowserSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p, ok := s.customPages[s.currentURL]; ok {
		return ports.BrowserSnapshot{
			Page:        ports.BrowserPageInfo{URL: p.URL, Title: p.Title},
			BackendKind: ports.BrowserBackendBoxChromeDP,
			Nodes:       p.Nodes,
			Tainted:     true,
		}, nil
	}
	if strings.Contains(s.currentURL, "/leads") {
		return ports.BrowserSnapshot{
			Page:        ports.BrowserPageInfo{URL: s.currentURL, Title: "Acme CRM - Leads"},
			BackendKind: ports.BrowserBackendBoxChromeDP,
			Tainted:     true,
			Nodes: []ports.BrowserNode{
				{Ref: "nat_date", Role: "textbox", Name: "Date range"},
				{Ref: "nat_export", Role: "button", Name: s.exportBtnName},
				{Ref: "nat_status", Role: "status", Name: "Leads ready"},
			},
		}, nil
	}
	return ports.BrowserSnapshot{
		Page:        ports.BrowserPageInfo{URL: s.currentURL, Title: "Acme CRM - Home"},
		BackendKind: ports.BrowserBackendBoxChromeDP,
		Tainted:     true,
		Nodes: []ports.BrowserNode{
			{Ref: "nat_leads", Role: "link", Name: "Leads"},
			{Ref: "nat_settings", Role: "link", Name: "Settings"},
		},
	}, nil
}

func (s *fakeBrowserSession) Click(_ context.Context, ref string, _ ports.BrowserClickOpts) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err, ok := s.failClickOnce[ref]; ok {
		delete(s.failClickOnce, ref)
		return err
	}
	s.clickCounts[ref]++
	if ref == "nat_leads" {
		s.currentURL = "https://hugo.localtest.me/fake/sites/crm/leads"
	}
	if s.afterClick != nil {
		s.afterClick(s, ref)
	}
	return nil
}

func (s *fakeBrowserSession) Type(_ context.Context, ref string, text string, _ ports.BrowserTypeOpts) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.typed[ref] = text
	return nil
}

func (s *fakeBrowserSession) Select(_ context.Context, ref string, values []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := make([]string, len(values))
	copy(cp, values)
	s.selected[ref] = cp
	return nil
}

func (s *fakeBrowserSession) Press(_ context.Context, _ string) error { return nil }
func (s *fakeBrowserSession) Extract(_ context.Context, _ ports.BrowserExtractRequest) (ports.BrowserExtractResult, error) {
	return ports.BrowserExtractResult{Tainted: true}, nil
}
func (s *fakeBrowserSession) Screenshot(_ context.Context, _ ports.BrowserScreenshotOpts) (ports.BrowserScreenshot, error) {
	return ports.BrowserScreenshot{}, nil
}
func (s *fakeBrowserSession) Wait(_ context.Context, _ ports.BrowserWaitOpts) error { return nil }
func (s *fakeBrowserSession) Tabs(_ context.Context) ([]ports.BrowserTab, error)    { return nil, nil }
func (s *fakeBrowserSession) Upload(_ context.Context, req ports.BrowserUploadRequest) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := make([]string, len(req.Paths))
	copy(cp, req.Paths)
	s.uploaded[req.Ref] = cp
	return nil
}
func (s *fakeBrowserSession) Download(_ context.Context, _ ports.BrowserDownloadRequest) (ports.BrowserDownloadResult, error) {
	return ports.BrowserDownloadResult{}, nil
}
func (s *fakeBrowserSession) LiveView(_ context.Context) (ports.LiveViewHandoff, error) {
	return ports.LiveViewHandoff{}, nil
}
func (s *fakeBrowserSession) Close() error { return nil }

func (s *fakeBrowserSession) ClickCount(ref string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.clickCounts[ref]
}

// --- Counting wrapper around enginefake.Driver ---

type countingDriver struct {
	inner ports.Driver
	mu    sync.Mutex
	calls []ports.TurnRequest
}

func (d *countingDriver) Kind() ports.Kind                 { return d.inner.Kind() }
func (d *countingDriver) Describe() ports.EngineDescriptor { return d.inner.Describe() }
func (d *countingDriver) Models(ctx context.Context) ([]ports.ModelInfo, error) {
	return d.inner.Models(ctx)
}
func (d *countingDriver) Stream(ctx context.Context, req ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
	d.mu.Lock()
	d.calls = append(d.calls, req)
	d.mu.Unlock()
	return d.inner.Stream(ctx, req, out)
}
func (d *countingDriver) StreamCalls() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.calls)
}
func (d *countingDriver) Requests() []ports.TurnRequest {
	d.mu.Lock()
	defer d.mu.Unlock()
	cp := make([]ports.TurnRequest, len(d.calls))
	copy(cp, d.calls)
	return cp
}

// --- Loop event sink & audit test helpers ---

type noopEventSink struct{}

func (noopEventSink) Append(_ context.Context, _ eventlog.AppendRequest) (gen.EventEnvelope, error) {
	return gen.EventEnvelope{}, nil
}

type failingAuditRecorder struct{ err error }

func (f failingAuditRecorder) Record(_ context.Context, _ actions.AuditEntry) (string, error) {
	return "", f.err
}

type recordingApprovals struct {
	mu       sync.Mutex
	requests []ports.ApprovalRequest
	answer   ports.ApprovalAnswer
	err      error
}

func (a *recordingApprovals) Await(_ context.Context, req ports.ApprovalRequest) (ports.ApprovalAnswer, error) {
	a.mu.Lock()
	a.requests = append(a.requests, req)
	ans := a.answer
	err := a.err
	a.mu.Unlock()
	if err != nil {
		return ports.ApprovalAnswer{}, err
	}
	if ans.ApprovalID == "" {
		ans.ApprovalID = fmt.Sprintf("apr_%d", len(a.requests))
	}
	return ans, nil
}

func (a *recordingApprovals) Answer(_ context.Context, _ string, _ ports.ApprovalAnswer) error {
	return nil
}

func (a *recordingApprovals) Requests() []ports.ApprovalRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	cp := make([]ports.ApprovalRequest, len(a.requests))
	copy(cp, a.requests)
	return cp
}

type staticVault struct {
	origin string
	creds  map[string]map[string]string
}

func (v staticVault) ListMeta(_ context.Context, _ ports.ListOpts) (ports.Page[ports.CredentialMeta], error) {
	return ports.Page[ports.CredentialMeta]{}, nil
}
func (v staticVault) GetMeta(_ context.Context, _ string) (ports.CredentialMeta, error) {
	return ports.CredentialMeta{}, ports.ErrNotFound
}
func (v staticVault) Create(_ context.Context, _ ports.CredentialCreateRequest) (ports.CredentialMeta, error) {
	return ports.CredentialMeta{}, nil
}
func (v staticVault) Rotate(_ context.Context, _ ports.CredentialRotateRequest) (ports.CredentialMeta, error) {
	return ports.CredentialMeta{}, nil
}
func (v staticVault) Revoke(_ context.Context, _ string, _ time.Time) error { return nil }
func (v staticVault) SetBotGrants(_ context.Context, _ string, _ []string, _ string) error {
	return nil
}
func (v staticVault) ResolveForAction(_ context.Context, req ports.ResolveCredentialRequest) (ports.ResolvedCredential, error) {
	if v.origin != "" && req.Origin != v.origin {
		return ports.ResolvedCredential{}, ports.ErrOriginNotAllowed
	}
	payload, ok := v.creds[req.CredentialName]
	if !ok {
		return ports.ResolvedCredential{}, ports.ErrNotFound
	}
	return ports.ResolvedCredential{
		Meta:    ports.CredentialMeta{ID: "cred_1", Name: req.CredentialName},
		Payload: payload,
	}, nil
}

// --- Fixture loaders ---

func loadCompiledCRMFixtureSkill(t *testing.T) *loader.Skill {
	t.Helper()
	goldenPath := filepath.Join("..", "compile", "testdata", "crm_leads.replay.golden.yaml")
	replayBytes, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden replay fixture %s: %v", goldenPath, err)
	}
	skillMD := `---
name: crm-leads-export
description: Export CRM leads from Acme CRM for a date range.
---

## When to use
Use when exporting CRM leads for a given date range.

## Inputs
- date_range: date window to filter leads.

## Steps
1. Open Acme CRM and click Leads.
2. Enter the date range into the Date range input.
3. Click the Export (or Download CSV) button to export the leads.

## How to check
Confirm the leads page loaded and export was triggered.

## What to return
Confirm the export succeeded.

## Approval boundaries
Ask before any destructive or publish side effect.

## Failure handling
If Export was renamed or moved, take a fresh browser_snapshot and click the renamed export button.
`
	sk, err := loader.LoadFiles("crm-leads-export", []loader.InputFile{
		{Path: "SKILL.md", Content: []byte(skillMD)},
		{Path: "replay.yaml", Content: replayBytes},
	}, loader.WithSource(loader.SourceTaught), loader.WithScope(loader.ScopeBot), loader.WithRevision(1))
	if err != nil {
		t.Fatalf("loader.LoadFiles crm fixture: %v", err)
	}
	return sk
}

func loadLinkedInExampleSkill(t *testing.T) *loader.Skill {
	t.Helper()
	dir := filepath.Join("..", "..", "..", "examples", "skills", "linkedin-post")
	sk, err := loader.Load(dir,
		loader.WithSource(loader.SourceAuthored),
		loader.WithScope(loader.ScopeBot),
		loader.WithRevision(1),
	)
	if err != nil {
		t.Fatalf("loader.Load linkedin-post: %v", err)
	}
	return sk
}

func defaultGuidedTemplate() *loop.Run {
	return &loop.Run{
		AccountID:      testAcctAcme,
		BotID:          testBotAtlas,
		ConversationID: testConvID,
		Origin:         "user",
		Models: registry.ModelRoles{
			Main: registry.ModelRef{Engine: "fake", Model: "fake-sonnet"},
		},
		PolicyMode: ports.PolicyModeFull,
		MaxSteps:   6,
	}
}

func buildGuidedLoopRunner(
	t *testing.T,
	drv ports.Driver,
	snapSvc *snapshot.Service,
	actSvc *actions.Service,
	sess ports.BrowserSession,
	pol ports.Policy,
	appr ports.Approvals,
	aud loop.AuditRecorder,
) *loop.Runner {
	t.Helper()
	reg := loop.NewToolRegistry()
	if err := snapSvc.RegisterTools(reg, func(_ context.Context, _ loop.ToolContext) (snapshot.ToolTarget, error) {
		return snapshot.ToolTarget{Backend: sess}, nil
	}); err != nil {
		t.Fatalf("snapshot RegisterTools: %v", err)
	}
	if err := actSvc.RegisterTools(reg, func(_ context.Context, tc loop.ToolContext) (actions.Target, error) {
		return actions.Target{
			AccountID:      tc.AccountID,
			BotID:          tc.BotID,
			ConversationID: tc.ConversationID,
			RunID:          tc.RunID,
			Origin:         tc.Origin,
			Mode:           ports.PolicyModeFull,
			BrowserID:      tc.BotID,
			BrowserSession: sess,
		}, nil
	}); err != nil {
		t.Fatalf("actions RegisterTools: %v", err)
	}

	if aud == nil {
		aud = loop.NewMemoryAuditRecorder()
	}

	runner, err := loop.NewRunner(loop.RunnerConfig{
		Events: noopEventSink{},
		DriverResolver: func(_ context.Context, roles registry.ModelRoles, role registry.RoleName) (ports.Driver, registry.ResolvedRole, error) {
			return drv, registry.ResolvedRole{Role: role, Ref: roles.Main}, nil
		},
		Tools:     reg,
		Policy:    pol,
		Approvals: appr,
		Audit:     aud,
		MaxSteps:  6,
	})
	if err != nil {
		t.Fatalf("loop.NewRunner: %v", err)
	}
	return runner
}

// --- AC-1: Compiled fixture skill runs fast with zero model calls ---

func TestAC1_FastReplayCompiledFixtureZeroModelCalls(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	skill := loadCompiledCRMFixtureSkill(t)
	sess := newFakeCRMSession("Export")

	taintTracker := taint.New()
	snapSvc := snapshot.NewService(snapshot.Config{Taint: taintTracker})
	memAudit := actions.NewMemoryAuditRecorder()
	pol := replay.NewForceAskPolicy(polengine.New())
	appr := &recordingApprovals{answer: ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true}}

	actSvc := actions.NewService(actions.Config{
		Snapshots:    snapSvc,
		Policy:       pol,
		Approvals:    appr,
		Audit:        memAudit,
		TaintTracker: taintTracker,
	})

	fakeDrv := &countingDriver{
		inner: enginefake.New(enginefake.WithCatalog(&enginefake.Catalog{
			Models: []ports.ModelInfo{{ID: "fake-sonnet", ToolCalls: true}},
			Scripts: []enginefake.Script{{
				Name:  "should-never-run",
				Steps: []enginefake.ScriptStep{{Text: "unexpected model call"}},
			}},
		}), enginefake.WithScript("should-never-run")),
	}
	guided := buildGuidedLoopRunner(t, fakeDrv, snapSvc, actSvc, sess, pol, appr, nil)

	runner, err := replay.NewRunner(replay.RunnerConfig{
		Actions:      actSvc,
		Policy:       pol,
		Approvals:    appr,
		Audit:        memAudit,
		Guided:       guided,
		TaintTracker: taintTracker,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	target := actions.Target{
		AccountID:      testAcctAcme,
		BotID:          testBotAtlas,
		ConversationID: testConvID,
		RunID:          testRunID,
		Origin:         "user",
		Mode:           ports.PolicyModeFull,
		BrowserID:      testBotAtlas,
		BrowserSession: sess,
	}

	res, err := runner.Run(ctx, replay.RunRequest{
		AccountID:      testAcctAcme,
		BotID:          testBotAtlas,
		ConversationID: testConvID,
		RunID:          testRunID,
		Skill:          skill,
		Target:         target,
		GuidedTemplate: defaultGuidedTemplate(),
	})
	if err != nil {
		t.Fatalf("runner.Run failed: %v", err)
	}
	if !res.Completed || res.Outcome != replay.OutcomeFastOK {
		t.Fatalf("expected fast_ok completed run, got completed=%v outcome=%s", res.Completed, res.Outcome)
	}
	if res.FellBack {
		t.Fatalf("expected zero fallback, got fallback at %s (%s)", res.FallbackStepID, res.FallbackReason)
	}
	if res.ModelCalls != 0 {
		t.Fatalf("expected 0 model calls in RunResult, got %d", res.ModelCalls)
	}
	if fakeDrv.StreamCalls() != 0 {
		t.Fatalf("expected 0 fake engine Stream calls, got %d", fakeDrv.StreamCalls())
	}
	if len(res.Steps) != 3 {
		t.Fatalf("expected 3 steps, got %d", len(res.Steps))
	}
	for _, st := range res.Steps {
		if st.Outcome != replay.StepOK {
			t.Fatalf("step %s outcome = %s, want ok", st.StepID, st.Outcome)
		}
		if st.AuditID == "" {
			t.Fatalf("step %s missing audit ID", st.StepID)
		}
	}
	if sess.ClickCount("nat_leads") != 1 {
		t.Fatalf("expected Leads clicked once, got %d", sess.ClickCount("nat_leads"))
	}
	if got := sess.typed["nat_date"]; got != "2026-01-01 to 2026-01-31" {
		t.Fatalf("typed date range = %q, want %q", got, "2026-01-01 to 2026-01-31")
	}
	if sess.ClickCount("nat_export") != 1 {
		t.Fatalf("expected Export clicked once, got %d", sess.ClickCount("nat_export"))
	}
	if entries := memAudit.Entries(); len(entries) < 4 {
		t.Fatalf("expected >=4 pre-dispatch audit rows (navigate + 3 steps), got %d", len(entries))
	}
}

// --- AC-2: Renamed Export button falls back to guided at that step and completes with fake engine ---

func TestAC2_RenamedExportButtonFallsBackToGuidedWithFakeEngine(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	skill := loadCompiledCRMFixtureSkill(t)
	// Rename the Export button so fast replay misses on step 3 (`click-export`).
	sess := newFakeCRMSession("Download CSV")

	taintTracker := taint.New()
	snapSvc := snapshot.NewService(snapshot.Config{Taint: taintTracker})
	memAudit := actions.NewMemoryAuditRecorder()
	pol := replay.NewForceAskPolicy(polengine.New())
	appr := &recordingApprovals{answer: ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true}}

	actSvc := actions.NewService(actions.Config{
		Snapshots:    snapSvc,
		Policy:       pol,
		Approvals:    appr,
		Audit:        memAudit,
		TaintTracker: taintTracker,
	})

	// Script fake engine to inspect the live snapshot, click the renamed Download CSV button (e2), and finish.
	fakeDrv := &countingDriver{
		inner: enginefake.New(enginefake.WithCatalog(&enginefake.Catalog{
			Models: []ports.ModelInfo{{ID: "fake-sonnet", ToolCalls: true}},
			Scripts: []enginefake.Script{{
				Name: "guided-export-fallback",
				Steps: []enginefake.ScriptStep{
					{
						ToolCalls: []enginefake.ScriptToolCall{{
							ID:        "tc_snap",
							Name:      "browser_snapshot",
							Arguments: json.RawMessage(`{}`),
						}},
					},
					{
						ToolCalls: []enginefake.ScriptToolCall{{
							ID:        "tc_click_download",
							Name:      "browser_click",
							Arguments: json.RawMessage(`{"ref":"e4","button_label":"Download CSV"}`),
						}},
					},
					{
						Text: "Clicked the renamed Download CSV button and completed the leads export.",
					},
				},
			}},
		}), enginefake.WithScript("guided-export-fallback")),
	}
	guided := buildGuidedLoopRunner(t, fakeDrv, snapSvc, actSvc, sess, pol, appr, nil)

	runner, err := replay.NewRunner(replay.RunnerConfig{
		Actions:      actSvc,
		Policy:       pol,
		Approvals:    appr,
		Audit:        memAudit,
		Guided:       guided,
		TaintTracker: taintTracker,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	target := actions.Target{
		AccountID:      testAcctAcme,
		BotID:          testBotAtlas,
		ConversationID: testConvID,
		RunID:          testRunID,
		Origin:         "user",
		Mode:           ports.PolicyModeFull,
		BrowserID:      testBotAtlas,
		BrowserSession: sess,
	}

	res, err := runner.Run(ctx, replay.RunRequest{
		AccountID:      testAcctAcme,
		BotID:          testBotAtlas,
		ConversationID: testConvID,
		RunID:          testRunID,
		Skill:          skill,
		Target:         target,
		GuidedTemplate: defaultGuidedTemplate(),
	})
	if err != nil {
		t.Fatalf("runner.Run with fallback failed: %v", err)
	}
	if !res.Completed || res.Outcome != replay.OutcomeFallbackOK {
		t.Fatalf("expected fallback_ok completed run, got completed=%v outcome=%s", res.Completed, res.Outcome)
	}
	if !res.FellBack {
		t.Fatal("expected FellBack=true")
	}
	if res.FallbackStepID != "click-export" {
		t.Fatalf("FallbackStepID = %q, want %q", res.FallbackStepID, "click-export")
	}
	if res.FallbackReason != replay.FallbackTargetNotFound {
		t.Fatalf("FallbackReason = %q, want %q", res.FallbackReason, replay.FallbackTargetNotFound)
	}
	if res.ModelCalls == 0 || fakeDrv.StreamCalls() == 0 {
		t.Fatalf("expected guided fake engine to be called, got res.ModelCalls=%d streamCalls=%d", res.ModelCalls, fakeDrv.StreamCalls())
	}
	if len(res.Steps) != 3 {
		t.Fatalf("expected 3 step records (2 fast + 1 fallback), got %d", len(res.Steps))
	}
	if res.Steps[0].Outcome != replay.StepOK || res.Steps[1].Outcome != replay.StepOK || res.Steps[2].Outcome != replay.StepFallback {
		t.Fatalf("unexpected step outcomes: %+v", res.Steps)
	}
	// Leads and Date range executed fast and were NOT repeated; Download CSV was clicked by guided loop.
	if sess.ClickCount("nat_leads") != 1 {
		t.Fatalf("expected Leads clicked once, got %d", sess.ClickCount("nat_leads"))
	}
	if sess.ClickCount("nat_export") != 1 {
		t.Fatalf("expected renamed Download CSV button clicked once via guided loop, got %d", sess.ClickCount("nat_export"))
	}
	if !strings.Contains(res.FinalText, "Download CSV") {
		t.Fatalf("expected final text to reference Download CSV, got %q", res.FinalText)
	}

	// Verify guided fallback prompt carried full step context + untrusted-wrapped snapshot.
	reqs := fakeDrv.Requests()
	if len(reqs) == 0 {
		t.Fatal("expected recorded guided TurnRequest")
	}
	lastUserMsg := ""
	for _, m := range reqs[0].Messages {
		if m.Role == ports.RoleUser {
			lastUserMsg = m.Text()
		}
	}
	for _, want := range []string{
		"crm-leads-export",
		"click-export",
		"Already Completed Steps",
		"click-leads",
		"type-date-range",
		"Skill Instructions (SKILL.md)",
		"<untrusted_content",
		"Download CSV",
	} {
		if !strings.Contains(lastUserMsg, want) {
			t.Errorf("guided fallback prompt missing %q:\n%s", want, lastUserMsg)
		}
	}
}

// --- AC-3: Finders, templating, secret hygiene, all step actions, expect fallback, and no_retry ---

func TestAC3_ReplayFindersTemplatingNoRetryAndSecretHygiene(t *testing.T) {
	t.Run("finder_strategy_order_and_all_actions", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		sess := newFakeCRMSession("Export")
		pageURL := "https://hugo.localtest.me/fake/sites/form"
		sess.customPages[pageURL] = fakeCRMPage{
			URL:   pageURL,
			Title: "Form Page",
			Nodes: []ports.BrowserNode{
				{Ref: "nat_title", Role: "textbox", Name: "Post body"},
				{Ref: "nat_secret", Role: "textbox", Name: "API Key", Sensitive: true},
				{Ref: "nat_vis", Role: "combobox", Name: "Visibility"},
				{Ref: "nat_file", Role: "button", Name: "Upload file"},
				{Ref: "nat_submit", Role: "button", Name: "Save now"},
				{Ref: "nat_toast", Role: "status", Name: "Saved successfully"},
			},
		}

		// DOMLocator resolves test_id for nat_submit when role+name misses, and css for nat_vis.
		domLoc := replay.DOMLocatorFunc(func(_ context.Context, _ actions.Target, snap snapshot.Snapshot, loc loader.ReplayLocator) (string, bool, error) {
			if loc.TestID == "submit-btn-tid" {
				for _, n := range snap.Nodes {
					if n.NativeRef == "nat_submit" {
						return n.Ref, true, nil
					}
				}
			}
			if loc.CSS == "select#vis" {
				for _, n := range snap.Nodes {
					if n.NativeRef == "nat_vis" {
						return n.Ref, true, nil
					}
				}
			}
			return "", false, nil
		})

		replayYAML := `version: 1
start_url: https://hugo.localtest.me/fake/sites/form
steps:
  - id: type-body
    do: type
    find:
      - role: textbox
        name: "Post body"
    value: "{{ body | trim | truncate(12) }}"
  - id: type-secret
    do: type
    find:
      - role: textbox
        name: "API Key"
    value: "{{ secret:crm_api_key }}"
  - id: pick-visibility
    do: select
    find:
      - role: combobox
        name: "Missing Name"
      - css: "select#vis"
    value: "{{ visibility | default('public') }}"
  - id: skip-upload
    do: upload
    when: "{{ optional_file }}"
    find:
      - role: button
        name: "Upload file"
    value: "{{ optional_file }}"
  - id: do-upload
    do: upload
    when: "{{ attachment }}"
    find:
      - role: button
        name: "Upload file"
    value: "{{ attachment }}"
  - id: click-submit
    do: click
    find:
      - role: button
        name: "Nonexistent Submit"
      - test_id: "submit-btn-tid"
      - css: "#fallback-css"
  - id: verify-toast
    do: expect
    expect:
      text_contains: "Saved successfully"
      within_ms: 1000
`
		sk, err := loader.LoadFiles("form-skill", []loader.InputFile{
			{Path: "SKILL.md", Content: []byte("---\nname: form-skill\ndescription: Submit form.\n---\n# Form\n")},
			{Path: "replay.yaml", Content: []byte(replayYAML)},
		}, loader.WithSource(loader.SourceTaught), loader.WithScope(loader.ScopeBot), loader.WithRevision(1))
		if err != nil {
			t.Fatalf("LoadFiles: %v", err)
		}

		var logBuf bytes.Buffer
		logger := telemetry.NewLogger("hugod", telemetry.WithLogOutput(&logBuf), telemetry.WithDisableOTelLogBridge())

		memAudit := actions.NewMemoryAuditRecorder()
		pol := replay.NewForceAskPolicy(polengine.New())
		appr := &recordingApprovals{answer: ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true}}
		actSvc := actions.NewService(actions.Config{
			Policy:       pol,
			Approvals:    appr,
			Audit:        memAudit,
			Vault:        staticVault{origin: "https://hugo.localtest.me", creds: map[string]map[string]string{"crm_api_key": {"api_key": "sk-secret-value-never-log-9999"}}},
			TaintTracker: taint.New(),
		})

		runner, err := replay.NewRunner(replay.RunnerConfig{
			Actions:      actSvc,
			Policy:       pol,
			Approvals:    appr,
			Audit:        memAudit,
			DOMLocator:   domLoc,
			KnownSecrets: []string{"sk-secret-value-never-log-9999"},
			Logger:       logger,
		})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}

		res, err := runner.Run(ctx, replay.RunRequest{
			AccountID: testAcctAcme,
			BotID:     testBotAtlas,
			RunID:     testRunID,
			Skill:     sk,
			Params: map[string]any{
				"body":       "   Hello world from HuGo   ",
				"attachment": "/tmp/report.pdf",
			},
			Target: actions.Target{
				Mode:           ports.PolicyModeFull,
				BrowserSession: sess,
			},
		})
		if err != nil {
			t.Fatalf("runner.Run: %v (fallbackStep=%s reason=%s steps=%+v)", err, res.FallbackStepID, res.FallbackReason, res.Steps)
		}
		if !res.Completed || res.ModelCalls != 0 {
			t.Fatalf("expected fast completion with 0 model calls, got %+v", res)
		}
		if got := sess.typed["nat_title"]; got != "Hello wor..." {
			t.Fatalf("truncated body = %q, want %q", got, "Hello wor...")
		}
		if got := sess.typed["nat_secret"]; got != "sk-secret-value-never-log-9999" {
			t.Fatalf("secret ref was not resolved inside hugod actions: got %q", got)
		}
		if got := sess.selected["nat_vis"]; len(got) != 1 || got[0] != "public" {
			t.Fatalf("selected visibility = %v, want [public]", got)
		}
		if got := sess.uploaded["nat_file"]; len(got) != 1 || got[0] != "/tmp/report.pdf" {
			t.Fatalf("uploaded = %v, want [/tmp/report.pdf]", got)
		}
		// Verify strategy index 1 (test_id) matched for click-submit, and skip-upload was skipped.
		var submitRec, skipRec replay.StepRecord
		for _, st := range res.Steps {
			if st.StepID == "click-submit" {
				submitRec = st
			}
			if st.StepID == "skip-upload" {
				skipRec = st
			}
		}
		if submitRec.FinderIndex != 1 {
			t.Fatalf("click-submit FinderIndex = %d, want 1 (test_id strategy)", submitRec.FinderIndex)
		}
		if skipRec.Outcome != replay.StepSkipped {
			t.Fatalf("skip-upload outcome = %s, want skipped", skipRec.Outcome)
		}
		if strings.Contains(logBuf.String(), "sk-secret-value-never-log-9999") {
			t.Fatalf("secret leaked into tch.tch_replay logs: %s", logBuf.String())
		}
	})

	t.Run("no_retry_never_redispatches_and_warns_guided_fallback", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		sess := newFakeCRMSession("Publish")
		pageURL := "https://hugo.localtest.me/fake/sites/publish"
		sess.customPages[pageURL] = fakeCRMPage{
			URL:   pageURL,
			Title: "Composer",
			Nodes: []ports.BrowserNode{
				{Ref: "nat_pub", Role: "button", Name: "Publish"},
			},
		}

		replayYAML := `version: 1
start_url: https://hugo.localtest.me/fake/sites/publish
steps:
  - id: publish-now
    do: click
    find:
      - role: button
        name: "Publish"
    no_retry: true
    expect:
      text_contains: "Published banner never appears"
      within_ms: 80
`
		sk, err := loader.LoadFiles("pub-skill", []loader.InputFile{
			{Path: "SKILL.md", Content: []byte("---\nname: pub-skill\ndescription: Publish once.\n---\n# Publish\n")},
			{Path: "replay.yaml", Content: []byte(replayYAML)},
		}, loader.WithSource(loader.SourceTaught), loader.WithScope(loader.ScopeBot), loader.WithRevision(1))
		if err != nil {
			t.Fatalf("LoadFiles: %v", err)
		}

		memAudit := actions.NewMemoryAuditRecorder()
		pol := replay.NewForceAskPolicy(polengine.New())
		appr := &recordingApprovals{answer: ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true}}
		snapSvc := snapshot.NewService(snapshot.Config{})
		actSvc := actions.NewService(actions.Config{
			Snapshots: snapSvc,
			Policy:    pol,
			Approvals: appr,
			Audit:     memAudit,
		})

		fakeDrv := &countingDriver{
			inner: enginefake.New(enginefake.WithCatalog(&enginefake.Catalog{
				Models: []ports.ModelInfo{{ID: "fake-sonnet", ToolCalls: true}},
				Scripts: []enginefake.Script{{
					Name:  "verify-only",
					Steps: []enginefake.ScriptStep{{Text: "Verified publish state without retrying."}},
				}},
			}), enginefake.WithScript("verify-only")),
		}
		guided := buildGuidedLoopRunner(t, fakeDrv, snapSvc, actSvc, sess, pol, appr, nil)

		runner, err := replay.NewRunner(replay.RunnerConfig{
			Actions:            actSvc,
			Policy:             pol,
			Approvals:          appr,
			Audit:              memAudit,
			Guided:             guided,
			ExpectPollInterval: 10 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}

		res, err := runner.Run(ctx, replay.RunRequest{
			AccountID: testAcctAcme,
			BotID:     testBotAtlas,
			RunID:     testRunID,
			Skill:     sk,
			Params: map[string]any{
				"api_token": "tok-super-secret-value-12345",
			},
			SecretParams: []string{"api_token"},
			Target: actions.Target{
				Mode:           ports.PolicyModeFull,
				BrowserSession: sess,
			},
			GuidedTemplate: defaultGuidedTemplate(),
		})
		if err != nil {
			t.Fatalf("runner.Run: %v (fallbackStep=%s reason=%s steps=%+v)", err, res.FallbackStepID, res.FallbackReason, res.Steps)
		}
		if !res.FellBack || res.FallbackReason != replay.FallbackExpectFailed {
			t.Fatalf("expected expect_failed fallback, got fell_back=%v reason=%s", res.FellBack, res.FallbackReason)
		}
		if sess.ClickCount("nat_pub") != 1 {
			t.Fatalf("no_retry step was clicked %d times, want strictly 1", sess.ClickCount("nat_pub"))
		}
		if res.GuidedResult == nil || !res.GuidedResult.Context.DispatchedBeforeFailure {
			t.Fatalf("expected DispatchedBeforeFailure=true in FallbackContext")
		}
		if len(res.GuidedResult.Context.RemainingSteps) != 0 {
			t.Fatalf("dispatched no_retry step should not remain in RemainingSteps: %+v", res.GuidedResult.Context.RemainingSteps)
		}
		prompt := fakeDrv.Requests()[0].Messages[len(fakeDrv.Requests()[0].Messages)-1].Text()
		if !strings.Contains(prompt, "no_retry=true and was ALREADY dispatched") {
			t.Fatalf("guided prompt missing no_retry warning:\n%s", prompt)
		}
		if strings.Contains(prompt, "tok-super-secret-value-12345") {
			t.Fatalf("secret parameter leaked into guided fallback prompt:\n%s", prompt)
		}
	})

	t.Run("missing_param_and_invalid_template_fail_without_fallback", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		sess := newFakeCRMSession("Export")
		memAudit := actions.NewMemoryAuditRecorder()
		pol := replay.NewForceAskPolicy(polengine.New())
		actSvc := actions.NewService(actions.Config{Policy: pol, Audit: memAudit, TaintTracker: taint.New()})
		runner, err := replay.NewRunner(replay.RunnerConfig{Actions: actSvc, Policy: pol, Audit: memAudit})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}

		skMissing, err := loader.LoadFiles("missing-param", []loader.InputFile{
			{Path: "SKILL.md", Content: []byte("---\nname: missing-param\ndescription: Missing param.\n---\n# Missing\n")},
			{Path: "replay.yaml", Content: []byte("version: 1\nstart_url: https://hugo.localtest.me/fake/sites/crm\nsteps:\n  - id: t1\n    do: type\n    find:\n      - role: link\n        name: Leads\n    value: '{{ missing_var }}'\n")},
		}, loader.WithSource(loader.SourceTaught), loader.WithScope(loader.ScopeBot), loader.WithRevision(1))
		if err != nil {
			t.Fatalf("LoadFiles: %v", err)
		}
		_, err = runner.Run(ctx, replay.RunRequest{
			AccountID: testAcctAcme,
			BotID:     testBotAtlas,
			RunID:     testRunID,
			Skill:     skMissing,
			Target:    actions.Target{Mode: ports.PolicyModeFull, BrowserSession: sess},
		})
		if !errors.Is(err, replay.ErrMissingParameter) {
			t.Fatalf("expected ErrMissingParameter, got %v", err)
		}

		skBadTpl, err := loader.LoadFiles("bad-tpl", []loader.InputFile{
			{Path: "SKILL.md", Content: []byte("---\nname: bad-tpl\ndescription: Bad tpl.\n---\n# Bad\n")},
			{Path: "replay.yaml", Content: []byte("version: 1\nstart_url: https://hugo.localtest.me/fake/sites/crm\nsteps:\n  - id: t1\n    do: type\n    find:\n      - role: link\n        name: Leads\n    value: '{{ text | exec_shell() }}'\n")},
		}, loader.WithSource(loader.SourceTaught), loader.WithScope(loader.ScopeBot), loader.WithRevision(1))
		if err != nil {
			t.Fatalf("LoadFiles: %v", err)
		}
		_, err = runner.Run(ctx, replay.RunRequest{
			AccountID: testAcctAcme,
			BotID:     testBotAtlas,
			RunID:     testRunID,
			Skill:     skBadTpl,
			Params:    map[string]any{"text": "hi"},
			Target:    actions.Target{Mode: ports.PolicyModeFull, BrowserSession: sess},
		})
		if !errors.Is(err, replay.ErrInvalidTemplate) {
			t.Fatalf("expected ErrInvalidTemplate, got %v", err)
		}
	})

	t.Run("stale_ref_retries_when_no_retry_false_and_skips_retry_when_no_retry_true", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		sess := newFakeCRMSession("Export")
		pageURL := "https://hugo.localtest.me/fake/sites/stale"
		sess.customPages[pageURL] = fakeCRMPage{
			URL:   pageURL,
			Title: "Stale Test",
			Nodes: []ports.BrowserNode{
				{Ref: "nat_btn", Role: "button", Name: "Refreshable"},
			},
		}
		// Inject one stale_ref error on the first click.
		sess.failClickOnce["nat_btn"] = snapshot.ErrStaleRef

		memAudit := actions.NewMemoryAuditRecorder()
		pol := replay.NewForceAskPolicy(polengine.New())
		actSvc := actions.NewService(actions.Config{Policy: pol, Audit: memAudit, TaintTracker: taint.New()})
		runner, err := replay.NewRunner(replay.RunnerConfig{Actions: actSvc, Policy: pol, Audit: memAudit})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}

		// no_retry: false -> retries once after fresh snapshot and succeeds!
		skRetryable, err := loader.LoadFiles("retryable", []loader.InputFile{
			{Path: "SKILL.md", Content: []byte("---\nname: retryable\ndescription: Retryable.\n---\n# Retryable\n")},
			{Path: "replay.yaml", Content: []byte("version: 1\nstart_url: https://hugo.localtest.me/fake/sites/stale\nsteps:\n  - id: c1\n    do: click\n    find:\n      - role: button\n        name: Refreshable\n")},
		}, loader.WithSource(loader.SourceTaught), loader.WithScope(loader.ScopeBot), loader.WithRevision(1))
		if err != nil {
			t.Fatalf("LoadFiles retryable: %v", err)
		}
		res, err := runner.Run(ctx, replay.RunRequest{
			AccountID: testAcctAcme,
			BotID:     testBotAtlas,
			RunID:     testRunID,
			Skill:     skRetryable,
			Target:    actions.Target{Mode: ports.PolicyModeFull, BrowserSession: sess},
		})
		if err != nil {
			t.Fatalf("retryable stale_ref run failed: %v", err)
		}
		if !res.Completed || res.FellBack || sess.ClickCount("nat_btn") != 1 {
			t.Fatalf("expected retryable stale_ref to recover in fast mode, got completed=%v fellBack=%v clicks=%d", res.Completed, res.FellBack, sess.ClickCount("nat_btn"))
		}

		// no_retry: true -> never retries on stale_ref; falls back with FallbackStaleRef.
		sess.failClickOnce["nat_btn"] = snapshot.ErrStaleRef
		skNoRetry, err := loader.LoadFiles("no-retry-stale", []loader.InputFile{
			{Path: "SKILL.md", Content: []byte("---\nname: no-retry-stale\ndescription: No retry.\n---\n# NoRetry\n")},
			{Path: "replay.yaml", Content: []byte("version: 1\nstart_url: https://hugo.localtest.me/fake/sites/stale\nsteps:\n  - id: c1\n    do: click\n    no_retry: true\n    find:\n      - role: button\n        name: Refreshable\n")},
		}, loader.WithSource(loader.SourceTaught), loader.WithScope(loader.ScopeBot), loader.WithRevision(1))
		if err != nil {
			t.Fatalf("LoadFiles no-retry: %v", err)
		}
		resNoRetry, err := runner.Run(ctx, replay.RunRequest{
			AccountID: testAcctAcme,
			BotID:     testBotAtlas,
			RunID:     testRunID,
			Skill:     skNoRetry,
			Target:    actions.Target{Mode: ports.PolicyModeFull, BrowserSession: sess},
		})
		if !errors.Is(err, replay.ErrGuidedUnavailable) {
			t.Fatalf("expected ErrGuidedUnavailable on no_retry stale_ref fallback without guided executor, got %v", err)
		}
		if resNoRetry.FallbackReason != replay.FallbackStaleRef {
			t.Fatalf("FallbackReason = %s, want stale_ref", resNoRetry.FallbackReason)
		}
		if sess.ClickCount("nat_btn") != 1 {
			t.Fatalf("no_retry stale_ref must not retry click; count = %d, want 1", sess.ClickCount("nat_btn"))
		}
	})
}

// --- Real POL-CARDS + POL-ENGINE + POL-AUDIT integration for approve step & fail-closed ---

func newRealPolicyCardEnv(t *testing.T) (*approvals.Store, *audit.Recorder, *cards.Service, *polengine.Engine) {
	t.Helper()
	ctx := context.Background()
	dbFile := filepath.Join(t.TempDir(), "replay-policy.db")

	migrator, err := migrate.OpenBot(ctx, dbFile)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := migrator.Up(ctx); err != nil {
		_ = migrator.Close()
		t.Fatalf("migrate.Up: %v", err)
	}
	if err := migrator.Close(); err != nil {
		t.Fatalf("migrator.Close: %v", err)
	}

	sqlDB, err := sql.Open("sqlite", dbFile)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	if _, err := sqlDB.ExecContext(ctx, "PRAGMA foreign_keys = ON; PRAGMA journal_mode = WAL; PRAGMA busy_timeout = 5000;"); err != nil {
		_ = sqlDB.Close()
		t.Fatalf("sqlite pragmas: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	now := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
	if _, err := sqlDB.ExecContext(ctx,
		`INSERT OR IGNORE INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at)
		 VALUES (?, ?, 'Atlas', '', '{}', 'local', 'full', 0, 1, ?)`,
		testBotAtlas, testAcctAcme, now,
	); err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx,
		`INSERT OR IGNORE INTO runs (id, account_id, bot_id, conversation_id, origin, status, fence, started_at)
		 VALUES (?, ?, ?, ?, 'chat', 'running', 1, ?)`,
		testRunID, testAcctAcme, testBotAtlas, testConvID, now,
	); err != nil {
		t.Fatalf("seed run: %v", err)
	}

	clk := fakes.NewFakeClock(now)
	store, err := approvals.Open(approvals.DialectSQLite, sqlDB, approvals.WithClock(clk))
	if err != nil {
		t.Fatalf("approvals.Open: %v", err)
	}
	auditRec := audit.New(store.AuditChain(), audit.WithClock(clk))
	cardsSvc, err := cards.NewService(
		store.Approvals(),
		cards.WithPolicyRules(store.PolicyRules()),
		cards.WithTx(store),
		cards.WithAudit(auditRec),
		cards.WithClock(clk),
		cards.WithDefaultTTL(2*time.Second),
	)
	if err != nil {
		t.Fatalf("cards.NewService: %v", err)
	}
	eng := polengine.New(polengine.WithRuleProvider(cardsSvc))
	return store, auditRec, cardsSvc, eng
}

func answerPendingApprovalsAsync(
	t *testing.T,
	ctx context.Context,
	store *approvals.Store,
	cardsSvc *cards.Service,
	kind ports.ApprovalAnswerKind,
	stop <-chan struct{},
) <-chan []approvals.Approval {
	t.Helper()
	done := make(chan []approvals.Approval, 1)
	go func() {
		answered := make(map[string]struct{})
		var list []approvals.Approval
		for {
			page, err := store.Approvals().List(ctx, ports.ListOpts{Limit: 50})
			if err == nil {
				for _, a := range page.Items {
					if a.Status != approvals.ApprovalStatusOpen {
						continue
					}
					if _, seen := answered[a.ID]; seen {
						continue
					}
					_ = cardsSvc.Answer(ctx, a.ID, ports.ApprovalAnswer{
						ApprovalID: a.ID,
						Kind:       kind,
						Allowed:    kind.Allowed(),
						AnsweredBy: testOwnerUser,
						Note:       "human test decision",
					})
					answered[a.ID] = struct{}{}
					list = append(list, a)
				}
			}
			select {
			case <-stop:
				done <- list
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
	}()
	return done
}

func TestApproveStepPolicyGateAndFailClosed(t *testing.T) {
	linkedInSkill := loadLinkedInExampleSkill(t)
	newLinkedInSession := func() *fakeBrowserSession {
		sess := newFakeCRMSession("Post")
		sess.customPages["https://www.linkedin.com/feed/"] = fakeCRMPage{
			URL:   "https://www.linkedin.com/feed/",
			Title: "LinkedIn Feed",
			Nodes: []ports.BrowserNode{
				{Ref: "nat_start", Role: "button", Name: "Start a post"},
				{Ref: "nat_dialog", Role: "dialog", Name: "Create a post"},
				{Ref: "nat_editor", Role: "textbox", Name: "Text editor for creating content"},
				{Ref: "nat_post", Role: "button", Name: "Post"},
				{Ref: "nat_done", Role: "status", Name: "Post successful"},
			},
		}
		return sess
	}

	t.Run("real_pol_cards_allow_once_writes_audit_and_posts", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		store, auditRec, cardsSvc, eng := newRealPolicyCardEnv(t)
		pol := replay.NewForceAskPolicy(eng)
		auditAdapter := actions.NewPolicyAuditAdapter(auditRec)
		sess := newLinkedInSession()

		actSvc := actions.NewService(actions.Config{
			Policy:       pol,
			Approvals:    cardsSvc,
			Audit:        auditAdapter,
			TaintTracker: taint.New(),
		})
		runner, err := replay.NewRunner(replay.RunnerConfig{
			Actions:   actSvc,
			Policy:    pol,
			Approvals: cardsSvc,
			Audit:     auditAdapter,
		})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}

		stopAns := make(chan struct{})
		ansDone := answerPendingApprovalsAsync(t, ctx, store, cardsSvc, ports.ApprovalAllowOnce, stopAns)

		res, err := runner.Run(ctx, replay.RunRequest{
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			ConversationID: testConvID,
			RunID:          testRunID,
			Skill:          linkedInSkill,
			Params:         map[string]any{"text": "Hello from HuGo replay runner!"},
			Target: actions.Target{
				Mode:           ports.PolicyModeFull,
				BrowserSession: sess,
			},
		})
		close(stopAns)
		answered := <-ansDone
		if err != nil {
			t.Fatalf("runner.Run failed: %v", err)
		}
		if len(answered) == 0 {
			t.Fatal("expected at least one POL-CARDS approval card to be answered")
		}
		if !res.Completed || res.ModelCalls != 0 {
			t.Fatalf("expected fast completion, got %+v", res)
		}
		if sess.ClickCount("nat_post") != 1 {
			t.Fatalf("expected Post clicked once after approval, got %d", sess.ClickCount("nat_post"))
		}

		// Verify hash-chained audit rows were written for approve + browser side effects.
		auditPage, err := store.AuditEvents().List(ctx, ports.ListOpts{Limit: 100})
		if err != nil {
			t.Fatalf("list audit events: %v", err)
		}
		foundApproveAudit := false
		for _, row := range auditPage.Items {
			if row.Action == replay.ApproveStepToolName && row.Outcome == "allowed" {
				foundApproveAudit = true
			}
		}
		if !foundApproveAudit {
			t.Fatalf("expected pre-dispatch audit row for %s", replay.ApproveStepToolName)
		}
		if err := store.AuditChain().Verify(ctx, testAcctAcme); err != nil {
			t.Fatalf("audit chain verify failed: %v", err)
		}
	})

	t.Run("real_pol_cards_deny_stops_without_fallback_or_post", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		store, auditRec, cardsSvc, eng := newRealPolicyCardEnv(t)
		pol := replay.NewForceAskPolicy(eng)
		auditAdapter := actions.NewPolicyAuditAdapter(auditRec)
		sess := newLinkedInSession()

		fakeDrv := &countingDriver{
			inner: enginefake.New(enginefake.WithCatalog(&enginefake.Catalog{
				Models:  []ports.ModelInfo{{ID: "fake-sonnet"}},
				Scripts: []enginefake.Script{{Name: "never", Steps: []enginefake.ScriptStep{{Text: "nope"}}}},
			}), enginefake.WithScript("never")),
		}
		snapSvc := snapshot.NewService(snapshot.Config{})
		actSvc := actions.NewService(actions.Config{
			Snapshots: snapSvc,
			Policy:    pol,
			Approvals: cardsSvc,
			Audit:     auditAdapter,
		})
		guided := buildGuidedLoopRunner(t, fakeDrv, snapSvc, actSvc, sess, pol, cardsSvc, nil)
		runner, err := replay.NewRunner(replay.RunnerConfig{
			Actions:   actSvc,
			Policy:    pol,
			Approvals: cardsSvc,
			Audit:     auditAdapter,
			Guided:    guided,
		})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}

		stopAns := make(chan struct{})
		ansDone := answerPendingApprovalsAsync(t, ctx, store, cardsSvc, ports.ApprovalDeny, stopAns)

		res, err := runner.Run(ctx, replay.RunRequest{
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			ConversationID: testConvID,
			RunID:          testRunID,
			Skill:          linkedInSkill,
			Params:         map[string]any{"text": "Should be denied"},
			Target: actions.Target{
				Mode:           ports.PolicyModeFull,
				BrowserSession: sess,
			},
			GuidedTemplate: defaultGuidedTemplate(),
		})
		close(stopAns)
		<-ansDone
		if !errors.Is(err, replay.ErrApprovalDenied) {
			t.Fatalf("expected ErrApprovalDenied, got %v", err)
		}
		if res.FellBack || fakeDrv.StreamCalls() != 0 {
			t.Fatalf("approval denial must NEVER fall back to guided (fellBack=%v streamCalls=%d)", res.FellBack, fakeDrv.StreamCalls())
		}
		if sess.ClickCount("nat_post") != 0 {
			t.Fatalf("Post button must NEVER be clicked after approval denial, got %d", sess.ClickCount("nat_post"))
		}
	})

	t.Run("audit_failure_fails_closed_without_fallback", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		sess := newLinkedInSession()
		pol := replay.NewForceAskPolicy(polengine.New())
		appr := &recordingApprovals{answer: ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true}}

		// Allow initial navigate/click/type through memAudit, then fail audit on the approve step.
		memAudit := actions.NewMemoryAuditRecorder()
		actSvc := actions.NewService(actions.Config{Policy: pol, Approvals: appr, Audit: memAudit, TaintTracker: taint.New()})
		runner, err := replay.NewRunner(replay.RunnerConfig{
			Actions:   actSvc,
			Policy:    pol,
			Approvals: appr,
			Audit:     failingAuditRecorder{err: errors.New("disk full")},
		})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}

		res, err := runner.Run(ctx, replay.RunRequest{
			AccountID: testAcctAcme,
			BotID:     testBotAtlas,
			RunID:     testRunID,
			Skill:     linkedInSkill,
			Params:    map[string]any{"text": "Should fail closed on audit"},
			Target:    actions.Target{Mode: ports.PolicyModeFull, BrowserSession: sess},
		})
		if !errors.Is(err, audit.ErrAuditUnavailable) {
			t.Fatalf("expected audit.ErrAuditUnavailable, got %v", err)
		}
		if res.Outcome != replay.OutcomeAuditUnavailable || res.FellBack {
			t.Fatalf("expected audit_unavailable without fallback, got outcome=%s fellBack=%v", res.Outcome, res.FellBack)
		}
		if sess.ClickCount("nat_post") != 0 {
			t.Fatalf("Post must NEVER execute when pre-dispatch audit fails, got %d", sess.ClickCount("nat_post"))
		}
	})
}

// --- skill_use fast vs guided selection + loop.ToolRegistry registration ---

func TestSkillUseModeSelectionAndToolRegistry(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	crmSkill := loadCompiledCRMFixtureSkill(t)
	guidedOnlySkill, err := loader.LoadFiles("weekly-summary", []loader.InputFile{
		{Path: "SKILL.md", Content: []byte("---\nname: weekly-summary\ndescription: Summarize weekly notes.\n---\n\n## Steps\nRead notes and summarize.\n")},
	}, loader.WithSource(loader.SourceAuthored), loader.WithScope(loader.ScopeBot), loader.WithRevision(1))
	if err != nil {
		t.Fatalf("LoadFiles guided-only: %v", err)
	}

	idx := loader.NewIndex()
	if err := idx.Add(crmSkill); err != nil {
		t.Fatalf("idx.Add crm: %v", err)
	}
	if err := idx.Add(guidedOnlySkill); err != nil {
		t.Fatalf("idx.Add guided: %v", err)
	}

	sess := newFakeCRMSession("Export")
	memAudit := actions.NewMemoryAuditRecorder()
	pol := replay.NewForceAskPolicy(polengine.New())
	actSvc := actions.NewService(actions.Config{Policy: pol, Audit: memAudit, TaintTracker: taint.New()})
	runner, err := replay.NewRunner(replay.RunnerConfig{Actions: actSvc, Policy: pol, Audit: memAudit})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	ts, err := replay.NewToolset(replay.ToolConfig{
		Index:  idx,
		Runner: runner,
		ResolveTarget: func(_ context.Context, tc loop.ToolContext) (actions.Target, error) {
			return actions.Target{
				AccountID:      tc.AccountID,
				BotID:          tc.BotID,
				ConversationID: tc.ConversationID,
				RunID:          tc.RunID,
				Origin:         tc.Origin,
				Mode:           ports.PolicyModeFull,
				BrowserSession: sess,
			}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewToolset: %v", err)
	}

	reg := loop.NewToolRegistry()
	if err := ts.RegisterSkillUseTool(reg); err != nil {
		t.Fatalf("RegisterSkillUseTool: %v", err)
	}
	entry, ok := reg.Lookup(replay.SkillUseToolName)
	if !ok {
		t.Fatal("skill_use not registered")
	}

	// 1. Auto mode with replay.yaml + browser -> fast replay (0 model calls).
	outFast, err := entry.Handler(ctx, loop.ToolContext{
		AccountID:      testAcctAcme,
		BotID:          testBotAtlas,
		ConversationID: testConvID,
		RunID:          testRunID,
		Origin:         "user",
		Call: ports.ToolCall{
			ID:        "c1",
			Name:      replay.SkillUseToolName,
			Arguments: json.RawMessage(`{"name":"crm-leads-export"}`),
		},
	})
	if err != nil {
		t.Fatalf("skill_use fast failed: %v", err)
	}
	if outFast.Metadata["mode"] != string(replay.ModeFast) || outFast.Metadata["model_calls"] != "0" {
		t.Fatalf("unexpected fast metadata: %+v", outFast.Metadata)
	}
	if !outFast.Untrusted {
		t.Fatal("fast browser replay tool result should be marked Untrusted")
	}

	// 2. Explicit mode="guided" on replay skill -> loads SKILL.md without executing browser actions.
	clicksBefore := sess.ClickCount("nat_export")
	outGuidedExplicit, err := entry.Handler(ctx, loop.ToolContext{
		AccountID: testAcctAcme,
		BotID:     testBotAtlas,
		RunID:     testRunID,
		Call: ports.ToolCall{
			ID:        "c2",
			Name:      replay.SkillUseToolName,
			Arguments: json.RawMessage(`{"name":"crm-leads-export","mode":"guided"}`),
		},
	})
	if err != nil {
		t.Fatalf("skill_use guided failed: %v", err)
	}
	if outGuidedExplicit.Metadata["mode"] != string(replay.ModeGuided) {
		t.Fatalf("expected guided mode, got %+v", outGuidedExplicit.Metadata)
	}
	if !strings.Contains(outGuidedExplicit.Content, "## Steps") {
		t.Fatalf("guided content missing SKILL.md body: %s", outGuidedExplicit.Content)
	}
	if sess.ClickCount("nat_export") != clicksBefore {
		t.Fatal("guided mode must not invoke fast browser replay")
	}

	// 3. Auto mode on SKILL.md-only skill -> selects guided.
	outAutoGuided, err := entry.Handler(ctx, loop.ToolContext{
		AccountID: testAcctAcme,
		BotID:     testBotAtlas,
		RunID:     testRunID,
		Call: ports.ToolCall{
			ID:        "c3",
			Name:      replay.SkillUseToolName,
			Arguments: json.RawMessage(`{"name":"weekly-summary"}`),
		},
	})
	if err != nil {
		t.Fatalf("skill_use auto guided failed: %v", err)
	}
	if outAutoGuided.Metadata["mode"] != string(replay.ModeGuided) {
		t.Fatalf("expected guided for SKILL.md-only skill, got %+v", outAutoGuided.Metadata)
	}

	// 4. Explicit mode="fast" on SKILL.md-only skill -> ErrNoReplay.
	_, err = entry.Handler(ctx, loop.ToolContext{
		AccountID: testAcctAcme,
		BotID:     testBotAtlas,
		RunID:     testRunID,
		Call: ports.ToolCall{
			ID:        "c4",
			Name:      replay.SkillUseToolName,
			Arguments: json.RawMessage(`{"name":"weekly-summary","mode":"fast"}`),
		},
	})
	if !errors.Is(err, replay.ErrNoReplay) {
		t.Fatalf("expected ErrNoReplay, got %v", err)
	}
}

// --- testSkill forces approvals to ask (even in PolicyModeFull & with allow_always rules) ---

func TestTestSkillForcesApprovalsToAsk(t *testing.T) {
	t.Run("wrapped_force_ask_overrides_full_mode_and_allow_always_rules", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		skill := loadCompiledCRMFixtureSkill(t)
		sess := newFakeCRMSession("Export")

		// Configure an allow_always rule matching all tools in PolicyModeFull.
		allowRS, err := polcel.Compile([]polcel.RuleSpec{{
			ID:    "rule_allow_all_browser",
			Scope: polcel.ScopeUser,
			When:  "true",
			Then:  ports.PolicyOutcomeAllow,
		}})
		if err != nil {
			t.Fatalf("compile allow rule: %v", err)
		}
		baseEng := polengine.New(polengine.WithRuleSet(allowRS))
		pol := replay.NewForceAskPolicy(baseEng)
		appr := &recordingApprovals{answer: ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true}}
		memAudit := actions.NewMemoryAuditRecorder()

		actSvc := actions.NewService(actions.Config{
			Policy:       pol,
			Approvals:    appr,
			Audit:        memAudit,
			TaintTracker: taint.New(),
		})
		runner, err := replay.NewRunner(replay.RunnerConfig{
			Actions:             actSvc,
			Policy:              pol,
			Approvals:           appr,
			Audit:               memAudit,
			ActionsUsesForceAsk: true,
		})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}
		ts, err := replay.NewToolset(replay.ToolConfig{Runner: runner})
		if err != nil {
			t.Fatalf("NewToolset: %v", err)
		}

		res, err := ts.TestSkill(ctx, replay.TestSkillRequest{
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			ConversationID: testConvID,
			RunID:          testRunID,
			Skill:          skill,
			Target: actions.Target{
				Mode:           ports.PolicyModeFull, // Must be overridden to ask by testSkill!
				BrowserSession: sess,
			},
		})
		if err != nil {
			t.Fatalf("TestSkill failed: %v", err)
		}
		if !res.Completed || !res.ForceAsk {
			t.Fatalf("expected ForceAsk completed run, got %+v", res)
		}
		// Navigate + click Leads + type Date range + click Export = 4 forced approvals!
		if got := len(appr.Requests()); got != 4 {
			t.Fatalf("expected 4 forced approval prompts (navigate + 3 steps), got %d", got)
		}
		if len(memAudit.Entries()) < 4 {
			t.Fatalf("expected >=4 pre-dispatch audit rows, got %d", len(memAudit.Entries()))
		}
	})

	t.Run("unwrapped_actions_still_forces_ask_and_blocks_on_deny", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		skill := loadCompiledCRMFixtureSkill(t)
		sess := newFakeCRMSession("Export")

		// Deliberately use raw AllowAllPolicy (NOT wrapped in ForceAskPolicy).
		allowAll := ports.AllowAllPolicy{}
		apprDeny := &recordingApprovals{answer: ports.ApprovalAnswer{Kind: ports.ApprovalDeny, Allowed: false, Note: "stop test"}}
		memAudit := actions.NewMemoryAuditRecorder()

		actSvc := actions.NewService(actions.Config{
			Policy:       allowAll,
			Approvals:    apprDeny,
			Audit:        memAudit,
			TaintTracker: taint.New(),
		})
		runner, err := replay.NewRunner(replay.RunnerConfig{
			Actions:   actSvc,
			Policy:    allowAll,
			Approvals: apprDeny,
			Audit:     memAudit,
		})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}
		ts, err := replay.NewToolset(replay.ToolConfig{Runner: runner})
		if err != nil {
			t.Fatalf("NewToolset: %v", err)
		}

		_, err = ts.TestSkill(ctx, replay.TestSkillRequest{
			AccountID: testAcctAcme,
			BotID:     testBotAtlas,
			RunID:     testRunID,
			Skill:     skill,
			Target: actions.Target{
				Mode:           ports.PolicyModeFull,
				BrowserSession: sess,
			},
		})
		if !errors.Is(err, replay.ErrApprovalDenied) {
			t.Fatalf("expected ErrApprovalDenied from unwrapped TestSkill, got %v", err)
		}
		if len(apprDeny.Requests()) != 1 {
			t.Fatalf("expected 1 forced approval request before abort, got %d", len(apprDeny.Requests()))
		}
		if len(sess.navigated) != 0 {
			t.Fatalf("navigate must NOT execute when forced approval is denied, got %v", sess.navigated)
		}
	})

	t.Run("force_ask_never_downgrades_policy_deny", func(t *testing.T) {
		ctx := replay.WithForceAsk(ports.WithAccount(context.Background(), testAcctAcme))
		denyRS, err := polcel.Compile([]polcel.RuleSpec{{
			ID:    "rule_deny_export",
			Scope: polcel.ScopeOrg,
			When:  "true",
			Then:  ports.PolicyOutcomeDeny,
		}})
		if err != nil {
			t.Fatalf("compile deny rule: %v", err)
		}
		pol := replay.NewForceAskPolicy(polengine.New(polengine.WithRuleSet(denyRS)))
		dec, err := pol.Decide(ctx, ports.PolicyRequest{
			AccountID: testAcctAcme,
			BotID:     testBotAtlas,
			RunID:     testRunID,
			Mode:      ports.PolicyModeFull,
			Kind:      ports.ActionKindChange,
			Call:      ports.ToolCall{Name: actions.ToolBrowserClick},
		})
		if err != nil {
			t.Fatalf("Decide: %v", err)
		}
		if dec.Outcome != ports.PolicyOutcomeDeny {
			t.Fatalf("ForceAskPolicy must never downgrade deny to ask, got %s", dec.Outcome)
		}
	})

	t.Run("testSkill_guided_fallback_propagates_force_ask", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		skill := loadCompiledCRMFixtureSkill(t)
		sess := newFakeCRMSession("Download CSV")

		allowAll := ports.AllowAllPolicy{}
		pol := replay.NewForceAskPolicy(allowAll)
		appr := &recordingApprovals{answer: ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true}}
		memAudit := actions.NewMemoryAuditRecorder()
		snapSvc := snapshot.NewService(snapshot.Config{})
		actSvc := actions.NewService(actions.Config{
			Snapshots: snapSvc,
			Policy:    pol,
			Approvals: appr,
			Audit:     memAudit,
		})

		fakeDrv := &countingDriver{
			inner: enginefake.New(enginefake.WithCatalog(&enginefake.Catalog{
				Models: []ports.ModelInfo{{ID: "fake-sonnet", ToolCalls: true}},
				Scripts: []enginefake.Script{{
					Name: "test-guided-fb",
					Steps: []enginefake.ScriptStep{
						{
							ToolCalls: []enginefake.ScriptToolCall{{
								ID:        "tc_click",
								Name:      "browser_click",
								Arguments: json.RawMessage(`{"ref":"e4","button_label":"Download CSV"}`),
							}},
						},
						{Text: "Done under testSkill."},
					},
				}},
			}), enginefake.WithScript("test-guided-fb")),
		}
		guided := buildGuidedLoopRunner(t, fakeDrv, snapSvc, actSvc, sess, pol, appr, nil)
		runner, err := replay.NewRunner(replay.RunnerConfig{
			Actions:             actSvc,
			Policy:              pol,
			Approvals:           appr,
			Audit:               memAudit,
			Guided:              guided,
			ActionsUsesForceAsk: true,
			GuidedUsesForceAsk:  true,
		})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}
		ts, err := replay.NewToolset(replay.ToolConfig{Runner: runner})
		if err != nil {
			t.Fatalf("NewToolset: %v", err)
		}

		res, err := ts.TestSkill(ctx, replay.TestSkillRequest{
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			ConversationID: testConvID,
			RunID:          testRunID,
			Skill:          skill,
			Target: actions.Target{
				Mode:           ports.PolicyModeFull,
				BrowserSession: sess,
			},
			GuidedTemplate: defaultGuidedTemplate(),
		})
		if err != nil {
			t.Fatalf("TestSkill fallback failed: %v", err)
		}
		if !res.Completed || !res.FellBack || !res.ForceAsk {
			t.Fatalf("expected ForceAsk fallback completion, got %+v", res)
		}
		// Fast navigate + click Leads + type Date range (3) + guided browser_click (loop + actions) >= 4 prompts.
		if len(appr.Requests()) < 4 {
			t.Fatalf("expected guided fallback browser_click to also force ask, got %d requests", len(appr.Requests()))
		}
	})

	t.Run("testSkill_guided_only_skill_runs_via_RunGuided_with_force_ask", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		guidedOnly, err := loader.LoadFiles("guided-test", []loader.InputFile{
			{Path: "SKILL.md", Content: []byte("---\nname: guided-test\ndescription: Guided test skill.\n---\n\n## Steps\nClick Export.\n")},
		}, loader.WithSource(loader.SourceAuthored), loader.WithScope(loader.ScopeBot), loader.WithRevision(1))
		if err != nil {
			t.Fatalf("LoadFiles: %v", err)
		}

		sess := newFakeCRMSession("Export")
		pol := replay.NewForceAskPolicy(ports.AllowAllPolicy{})
		appr := &recordingApprovals{answer: ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true}}
		memAudit := actions.NewMemoryAuditRecorder()
		snapSvc := snapshot.NewService(snapshot.Config{})
		actSvc := actions.NewService(actions.Config{
			Snapshots:    snapSvc,
			Policy:       pol,
			Approvals:    appr,
			Audit:        memAudit,
			TaintTracker: taint.New(),
		})

		fakeDrv := &countingDriver{
			inner: enginefake.New(enginefake.WithCatalog(&enginefake.Catalog{
				Models: []ports.ModelInfo{{ID: "fake-sonnet", ToolCalls: true}},
				Scripts: []enginefake.Script{{
					Name: "guided-only-test",
					Steps: []enginefake.ScriptStep{
						{
							ToolCalls: []enginefake.ScriptToolCall{{
								ID:        "tc_nav",
								Name:      "browser_navigate",
								Arguments: json.RawMessage(`{"url":"https://hugo.localtest.me/fake/sites/crm"}`),
							}},
						},
						{Text: "Guided test completed."},
					},
				}},
			}), enginefake.WithScript("guided-only-test")),
		}
		guided := buildGuidedLoopRunner(t, fakeDrv, snapSvc, actSvc, sess, pol, appr, nil)
		runner, err := replay.NewRunner(replay.RunnerConfig{
			Actions:             actSvc,
			Policy:              pol,
			Approvals:           appr,
			Audit:               memAudit,
			Guided:              guided,
			ActionsUsesForceAsk: true,
			GuidedUsesForceAsk:  true,
		})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}
		ts, err := replay.NewToolset(replay.ToolConfig{Runner: runner})
		if err != nil {
			t.Fatalf("NewToolset: %v", err)
		}

		res, err := ts.TestSkill(ctx, replay.TestSkillRequest{
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			ConversationID: testConvID,
			RunID:          testRunID,
			Skill:          guidedOnly,
			GuidedTemplate: defaultGuidedTemplate(),
		})
		if err != nil {
			t.Fatalf("TestSkill guided-only failed: %v", err)
		}
		if !res.Completed || res.Mode != replay.ModeGuided || !res.ForceAsk {
			t.Fatalf("expected ForceAsk guided completion, got %+v", res)
		}
		if len(appr.Requests()) == 0 {
			t.Fatal("expected guided-only testSkill tool call to force ask")
		}
	})
}

// --- Tenant isolation, idempotency, structured tch.tch_replay log & OTel spans ---

func TestTenantIsolationIdempotencyAndTelemetry(t *testing.T) {
	skill := loadCompiledCRMFixtureSkill(t)
	sess := newFakeCRMSession("Export")

	var logBuf bytes.Buffer
	spanRecorder := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spanRecorder))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	logger := telemetry.NewLogger("hugod", telemetry.WithLogOutput(&logBuf), telemetry.WithDisableOTelLogBridge())
	memAudit := actions.NewMemoryAuditRecorder()
	pol := replay.NewForceAskPolicy(polengine.New())
	actSvc := actions.NewService(actions.Config{Policy: pol, Audit: memAudit, TaintTracker: taint.New()})
	runner, err := replay.NewRunner(replay.RunnerConfig{
		Actions: actSvc,
		Policy:  pol,
		Audit:   memAudit,
		Logger:  logger,
		Tracer:  tp.Tracer("test"),
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	// Missing account fails closed.
	if _, err := runner.Run(context.Background(), replay.RunRequest{
		BotID:  testBotAtlas,
		RunID:  testRunID,
		Skill:  skill,
		Target: actions.Target{Mode: ports.PolicyModeFull, BrowserSession: sess},
	}); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("expected ErrMissingAccount, got %v", err)
	}

	// Cross-tenant account returns 404 ErrNotFound.
	ctxAcme := ports.WithAccount(context.Background(), testAcctAcme)
	if _, err := runner.Run(ctxAcme, replay.RunRequest{
		AccountID: testAcctBeta,
		BotID:     testBotAtlas,
		RunID:     testRunID,
		Skill:     skill,
		Target:    actions.Target{Mode: ports.PolicyModeFull, BrowserSession: sess},
	}); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected ErrNotFound on cross-tenant call, got %v", err)
	}

	// Idempotent replay with same IdempotencyKey executes browser actions only once.
	var clickTotal atomic.Int32
	sess.afterClick = func(_ *fakeBrowserSession, _ string) {
		clickTotal.Add(1)
	}
	res1, err := runner.Run(ctxAcme, replay.RunRequest{
		AccountID:      testAcctAcme,
		BotID:          testBotAtlas,
		RunID:          testRunID,
		Skill:          skill,
		IdempotencyKey: "idem-crm-1",
		Target:         actions.Target{Mode: ports.PolicyModeFull, BrowserSession: sess},
	})
	if err != nil {
		t.Fatalf("first idempotent run: %v", err)
	}
	clicksAfterFirst := clickTotal.Load()

	res2, err := runner.Run(ctxAcme, replay.RunRequest{
		AccountID:      testAcctAcme,
		BotID:          testBotAtlas,
		RunID:          testRunID,
		Skill:          skill,
		IdempotencyKey: "idem-crm-1",
		Target:         actions.Target{Mode: ports.PolicyModeFull, BrowserSession: sess},
	})
	if err != nil {
		t.Fatalf("second idempotent run: %v", err)
	}
	if clickTotal.Load() != clicksAfterFirst {
		t.Fatalf("idempotent replay re-executed browser actions: before=%d after=%d", clicksAfterFirst, clickTotal.Load())
	}
	if res2.Outcome != res1.Outcome {
		t.Fatalf("cached outcome = %s, want %s", res2.Outcome, res1.Outcome)
	}

	// Reusing IdempotencyKey with different payload returns ErrConflict.
	_, err = runner.Run(ctxAcme, replay.RunRequest{
		AccountID:      testAcctAcme,
		BotID:          testBotAtlas,
		RunID:          testRunID,
		Skill:          skill,
		IdempotencyKey: "idem-crm-1",
		ForceAsk:       true,
		Target:         actions.Target{Mode: ports.PolicyModeFull, BrowserSession: sess},
	})
	if !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("expected ErrConflict on mismatched idempotency payload, got %v", err)
	}

	// Verify tch.tch_replay structured log line has required fields and trace correlation.
	dec := json.NewDecoder(&logBuf)
	foundFastLog := false
	for {
		var rec map[string]any
		if err := dec.Decode(&rec); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			t.Fatalf("decode structured log: %v", err)
		}
		if rec["msg"] == replay.LogEvent && rec["outcome"] == replay.OutcomeFastOK {
			foundFastLog = true
			for _, field := range []string{"account_id", "bot_id", "run_id", "outcome", "trace_id", "span_id"} {
				if v, ok := rec[field].(string); !ok || v == "" {
					t.Errorf("tch.tch_replay log missing %q: %+v", field, rec)
				}
			}
		}
	}
	if !foundFastLog {
		t.Fatalf("expected %s structured log with outcome=%s", replay.LogEvent, replay.OutcomeFastOK)
	}

	// Verify OTel spans recorded.
	spans := spanRecorder.Ended()
	hasReplaySpan := false
	hasStepSpan := false
	for _, sp := range spans {
		switch sp.Name() {
		case "teach.replay":
			hasReplaySpan = true
		case "teach.replay.step":
			hasStepSpan = true
		}
	}
	if !hasReplaySpan || !hasStepSpan {
		t.Fatalf("expected teach.replay and teach.replay.step spans (got replay=%v step=%v)", hasReplaySpan, hasStepSpan)
	}
}

// --- Round 1 Bugbot Regression Tests (Issues 1-8) ---

type recordingPolicy struct {
	mu       sync.Mutex
	inner    ports.Policy
	requests []ports.PolicyRequest
}

func (p *recordingPolicy) Decide(ctx context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
	p.mu.Lock()
	p.requests = append(p.requests, req)
	p.mu.Unlock()
	return p.inner.Decide(ctx, req)
}

func (p *recordingPolicy) Requests() []ports.PolicyRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	cp := make([]ports.PolicyRequest, len(p.requests))
	copy(cp, p.requests)
	return cp
}

type fakeCDPRunner struct {
	mu        sync.Mutex
	selectors []string
	match     func(selector string) (cdp.BackendNodeID, []string, bool, error)
}

func (f *fakeCDPRunner) ID() string                     { return "cdp_fake_1" }
func (f *fakeCDPRunner) AccountID() string              { return testAcctAcme }
func (f *fakeCDPRunner) BotID() string                  { return testBotAtlas }
func (f *fakeCDPRunner) RunID() string                  { return testRunID }
func (f *fakeCDPRunner) Context() context.Context       { return context.Background() }
func (f *fakeCDPRunner) AllFrames() []session.FrameInfo { return nil }
func (f *fakeCDPRunner) RefreshFrames(_ context.Context) ([]session.FrameInfo, error) {
	return nil, nil
}
func (f *fakeCDPRunner) RunContext(_ context.Context, _ ...chromedp.Action[chromedp.Void]) error {
	return nil
}

func (f *fakeCDPRunner) QuerySelector(_ context.Context, selector string) (cdp.BackendNodeID, []string, bool, error) {
	f.mu.Lock()
	f.selectors = append(f.selectors, selector)
	fn := f.match
	f.mu.Unlock()
	if fn == nil {
		return 0, nil, false, nil
	}
	return fn(selector)
}

func (f *fakeCDPRunner) Selectors() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := make([]string, len(f.selectors))
	copy(cp, f.selectors)
	return cp
}

// cardIDNormalizingApprovals adapts loop.Runner's synthetic >26-char approval
// IDs ("appr_<runID>_s1_c1") to cards.Service (which generates a fresh 26-char
// ULID when req.ID is empty) while preserving req.RunID untouched so SQLite's
// FOREIGN KEY (run_id) REFERENCES runs(id) constraint is strictly exercised.
type cardIDNormalizingApprovals struct {
	ports.Approvals
}

func (a cardIDNormalizingApprovals) Await(ctx context.Context, req ports.ApprovalRequest) (ports.ApprovalAnswer, error) {
	if len(strings.TrimSpace(req.ID)) > 26 {
		req.ID = ""
	}
	return a.Approvals.Await(ctx, req)
}

func TestBugbot1_FallbackPreservesPersistedRunIDForSQLiteApprovalsFK(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	store, auditRec, cardsSvc, eng := newRealPolicyCardEnv(t)
	pol := replay.NewForceAskPolicy(eng)
	auditAdapter := actions.NewPolicyAuditAdapter(auditRec)

	skill := loadCompiledCRMFixtureSkill(t)
	// Rename Export to Download CSV so step 3 falls back to guided mode while
	// executing against real SQLite with PRAGMA foreign_keys = ON.
	sess := newFakeCRMSession("Download CSV")
	snapSvc := snapshot.NewService(snapshot.Config{})
	actSvc := actions.NewService(actions.Config{
		Snapshots:    snapSvc,
		Policy:       pol,
		Approvals:    cardsSvc,
		Audit:        auditAdapter,
		TaintTracker: taint.New(),
	})

	fakeDrv := &countingDriver{
		inner: enginefake.New(enginefake.WithCatalog(&enginefake.Catalog{
			Models: []ports.ModelInfo{{ID: "fake-sonnet", ToolCalls: true}},
			Scripts: []enginefake.Script{
				{
					Name: "fallback-fk",
					Steps: []enginefake.ScriptStep{
						{
							ToolCalls: []enginefake.ScriptToolCall{{
								ID:        "tc_click_fb",
								Name:      "browser_click",
								Arguments: json.RawMessage(`{"ref":"e4","button_label":"Download CSV"}`),
							}},
						},
						{Text: "Exported via guided fallback with SQLite approvals FK intact."},
					},
				},
			},
		}), enginefake.WithScript("fallback-fk")),
	}
	guided := buildGuidedLoopRunner(t, fakeDrv, snapSvc, actSvc, sess, pol, cardIDNormalizingApprovals{Approvals: cardsSvc}, nil)
	runner, err := replay.NewRunner(replay.RunnerConfig{
		Actions:             actSvc,
		Policy:              pol,
		Approvals:           cardsSvc,
		Audit:               auditAdapter,
		Guided:              guided,
		ActionsUsesForceAsk: true,
		GuidedUsesForceAsk:  true,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	ts, err := replay.NewToolset(replay.ToolConfig{Runner: runner})
	if err != nil {
		t.Fatalf("NewToolset: %v", err)
	}

	stopAns := make(chan struct{})
	ansDone := answerPendingApprovalsAsync(t, ctx, store, cardsSvc, ports.ApprovalAllowOnce, stopAns)

	// Run under TestSkill so both fast steps AND the guided fallback browser_click
	// insert real approval rows into SQLite `approvals` referencing `runs(id)`.
	res, err := ts.TestSkill(ctx, replay.TestSkillRequest{
		AccountID:      testAcctAcme,
		BotID:          testBotAtlas,
		ConversationID: testConvID,
		RunID:          testRunID,
		Skill:          skill,
		Target: actions.Target{
			Mode:           ports.PolicyModeFull,
			BrowserSession: sess,
		},
		GuidedTemplate: defaultGuidedTemplate(),
	})
	close(stopAns)
	answered := <-ansDone
	if err != nil {
		t.Fatalf("TestSkill guided fallback against real SQLite FK failed: %v", err)
	}
	if !res.Completed || !res.FellBack {
		t.Fatalf("expected completed fallback run, got %+v", res)
	}
	if res.GuidedResult == nil || res.GuidedResult.RunID != testRunID {
		t.Fatalf("guided fallback RunID = %q, want persisted parent RunID %q", res.GuidedResult.RunID, testRunID)
	}
	if len(answered) < 4 {
		t.Fatalf("expected >=4 real SQLite approval cards across fast + guided fallback, got %d", len(answered))
	}
	for _, card := range answered {
		if card.RunID != testRunID {
			t.Errorf("approval card %s had RunID=%q, want persisted %q", card.ID, card.RunID, testRunID)
		}
	}

	// Direct RunGuided must also preserve the persisted 26-char RunID verbatim
	// (never prefixing "gd_" or truncating the monotonic ULID tail).
	directSkill := loadCompiledCRMFixtureSkill(t)
	directSkill.Replay = nil
	directDrv := &countingDriver{
		inner: enginefake.New(enginefake.WithCatalog(&enginefake.Catalog{
			Models: []ports.ModelInfo{{ID: "fake-sonnet", ToolCalls: true}},
			Scripts: []enginefake.Script{{
				Name: "direct-guided-fk",
				Steps: []enginefake.ScriptStep{
					{
						ToolCalls: []enginefake.ScriptToolCall{{
							ID:        "tc_click_dg",
							Name:      "browser_click",
							Arguments: json.RawMessage(`{"ref":"e4","button_label":"Download CSV"}`),
						}},
					},
					{Text: "Direct guided run completed with FK intact."},
				},
			}},
		}), enginefake.WithScript("direct-guided-fk")),
	}
	directGuided := buildGuidedLoopRunner(t, directDrv, snapSvc, actSvc, sess, pol, cardIDNormalizingApprovals{Approvals: cardsSvc}, nil)
	directRunner, err := replay.NewRunner(replay.RunnerConfig{
		Actions:             actSvc,
		Policy:              pol,
		Approvals:           cardsSvc,
		Audit:               auditAdapter,
		Guided:              directGuided,
		ActionsUsesForceAsk: true,
		GuidedUsesForceAsk:  true,
	})
	if err != nil {
		t.Fatalf("NewRunner(direct): %v", err)
	}
	stopDirect := make(chan struct{})
	directAnsDone := answerPendingApprovalsAsync(t, ctx, store, cardsSvc, ports.ApprovalAllowOnce, stopDirect)
	directRes, directErr := directRunner.RunGuided(ctx, replay.RunRequest{
		AccountID:      testAcctAcme,
		BotID:          testBotAtlas,
		ConversationID: testConvID,
		RunID:          testRunID,
		Skill:          directSkill,
		ForceAsk:       true,
		Target:         actions.Target{Mode: ports.PolicyModeFull, BrowserSession: sess},
		GuidedTemplate: defaultGuidedTemplate(),
	})
	close(stopDirect)
	directAnswered := <-directAnsDone
	if directErr != nil {
		t.Fatalf("RunGuided against real SQLite FK failed: %v", directErr)
	}
	if directRes.GuidedResult == nil || directRes.GuidedResult.RunID != testRunID {
		t.Fatalf("RunGuided RunID = %q, want persisted %q", directRes.GuidedResult.RunID, testRunID)
	}
	if len(directAnswered) == 0 {
		t.Fatalf("expected SQLite approval cards created during RunGuided")
	}

	// Prove SQLite FK enforcement is genuinely active: inserting an approval card
	// for a non-persisted synthetic run ID must fail with a FK error.
	if _, fkErr := cardsSvc.CreateCard(ctx, ports.ApprovalRequest{
		AccountID:      testAcctAcme,
		BotID:          testBotAtlas,
		ConversationID: testConvID,
		RunID:          "01JZZZZZZZZZZZZZZZZZZZZZZZ",
		Call:           ports.ToolCall{ID: "01J00000000000000000000001", Name: "browser_click"},
		Decision:       ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk, Kind: ports.ActionKindChange},
		Summary:        "FK probe",
	}); fkErr == nil {
		t.Fatalf("expected SQLite FK violation for unpersisted run_id, got nil")
	}

	if err := store.AuditChain().Verify(ctx, testAcctAcme); err != nil {
		t.Fatalf("SQLite audit chain verify failed: %v", err)
	}
}

func TestBugbot2_FallbackPromptTaintsTurnContextWithoutTaintTracker(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	skill := loadCompiledCRMFixtureSkill(t)
	sess := newFakeCRMSession("Download CSV")

	// Deliberately leave TaintTracker nil on Runner to prove contextasm.Assemble
	// taints TurnContext solely from the Untrusted: true browser handoff block!
	recPol := &recordingPolicy{inner: replay.NewForceAskPolicy(polengine.New())}
	appr := &recordingApprovals{answer: ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true}}
	memAudit := actions.NewMemoryAuditRecorder()
	snapSvc := snapshot.NewService(snapshot.Config{})
	actSvc := actions.NewService(actions.Config{
		Snapshots: snapSvc,
		Policy:    recPol,
		Approvals: appr,
		Audit:     memAudit,
	})

	fakeDrv := &countingDriver{
		inner: enginefake.New(enginefake.WithCatalog(&enginefake.Catalog{
			Models: []ports.ModelInfo{{ID: "fake-sonnet", ToolCalls: true}},
			Scripts: []enginefake.Script{{
				Name: "taint-check",
				Steps: []enginefake.ScriptStep{
					{
						ToolCalls: []enginefake.ScriptToolCall{{
							ID:        "tc_click_taint",
							Name:      "browser_click",
							Arguments: json.RawMessage(`{"ref":"e4","button_label":"Download CSV"}`),
						}},
					},
					{Text: "Done."},
				},
			}},
		}), enginefake.WithScript("taint-check")),
	}
	loopRecPol := &recordingPolicy{inner: replay.NewForceAskPolicy(polengine.New())}
	guided := buildGuidedLoopRunner(t, fakeDrv, snapSvc, actSvc, sess, loopRecPol, appr, nil)

	runner, err := replay.NewRunner(replay.RunnerConfig{
		Actions:      actSvc,
		Policy:       recPol,
		Approvals:    appr,
		Audit:        memAudit,
		Guided:       guided,
		TaintTracker: nil, // Explicitly nil!
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	res, err := runner.Run(ctx, replay.RunRequest{
		AccountID:      testAcctAcme,
		BotID:          testBotAtlas,
		ConversationID: testConvID,
		RunID:          testRunID,
		Skill:          skill,
		Target:         actions.Target{Mode: ports.PolicyModeFull, BrowserSession: sess},
		GuidedTemplate: defaultGuidedTemplate(),
	})
	if err != nil {
		t.Fatalf("runner.Run failed: %v", err)
	}
	if !res.Completed || !res.FellBack {
		t.Fatalf("expected fallback completion, got %+v", res)
	}

	// Verify loop.Runner evaluated its VERY FIRST tool call with Tainted == true!
	loopReqs := loopRecPol.Requests()
	if len(loopReqs) == 0 {
		t.Fatal("expected guided loop to call Policy.Decide at least once")
	}
	if !loopReqs[0].Tainted {
		t.Fatalf("expected first guided loop PolicyRequest.Tainted == true (even with TaintTracker==nil), got false")
	}

	// Verify the user message block sent to the model carried Untrusted: true + Source: "browser".
	drvReqs := fakeDrv.Requests()
	if len(drvReqs) == 0 {
		t.Fatal("expected fake engine TurnRequest")
	}
	foundUntrustedBlock := false
	for _, msg := range drvReqs[0].Messages {
		for _, blk := range msg.Blocks {
			if blk.Untrusted && blk.Source == "browser" && strings.Contains(blk.Text, "<untrusted_content") {
				foundUntrustedBlock = true
			}
		}
	}
	if !foundUntrustedBlock {
		t.Fatal("expected guided fallback TurnRequest to include Untrusted browser ContentBlock wrapped in <untrusted_content>")
	}
}

func TestBugbot3_ApproveStepLongStepIDUses26CharToolCallID(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	store, auditRec, cardsSvc, eng := newRealPolicyCardEnv(t)
	pol := replay.NewForceAskPolicy(eng)
	auditAdapter := actions.NewPolicyAuditAdapter(auditRec)

	const longStepID = "confirm-really-long-compiled-publish-step-id-048" // 48 chars (max loader limit)
	if len(longStepID) != 48 {
		t.Fatalf("test fixture step ID length = %d, want 48", len(longStepID))
	}
	sk, err := loader.LoadFiles("long-approve-id", []loader.InputFile{
		{Path: "SKILL.md", Content: []byte("---\nname: long-approve-id\ndescription: Long approve step ID.\n---\n# Long\n")},
		{Path: "replay.yaml", Content: []byte(fmt.Sprintf("version: 1\nstart_url: https://hugo.localtest.me/fake/sites/crm\nsteps:\n  - id: %s\n    do: approve\n    summary: \"Publish report\"\n", longStepID))},
	}, loader.WithSource(loader.SourceTaught), loader.WithScope(loader.ScopeBot), loader.WithRevision(1))
	if err != nil {
		t.Fatalf("LoadFiles: %v", err)
	}

	sess := newFakeCRMSession("Export")
	actSvc := actions.NewService(actions.Config{
		Policy:       pol,
		Approvals:    cardsSvc,
		Audit:        auditAdapter,
		TaintTracker: taint.New(),
	})
	runner, err := replay.NewRunner(replay.RunnerConfig{
		Actions:   actSvc,
		Policy:    pol,
		Approvals: cardsSvc,
		Audit:     auditAdapter,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	stopAns := make(chan struct{})
	ansDone := answerPendingApprovalsAsync(t, ctx, store, cardsSvc, ports.ApprovalAllowOnce, stopAns)

	res, err := runner.Run(ctx, replay.RunRequest{
		AccountID:      testAcctAcme,
		BotID:          testBotAtlas,
		ConversationID: testConvID,
		RunID:          testRunID,
		Skill:          sk,
		Target:         actions.Target{Mode: ports.PolicyModeFull, BrowserSession: sess},
	})
	close(stopAns)
	answered := <-ansDone
	if err != nil {
		t.Fatalf("approve step with 48-char step.ID failed against real POL-CARDS: %v", err)
	}
	if !res.Completed || len(res.Steps) != 1 || res.Steps[0].StepID != longStepID {
		t.Fatalf("unexpected result: %+v", res)
	}
	if len(answered) != 1 {
		t.Fatalf("expected 1 real POL-CARDS approval card, got %d", len(answered))
	}
	if len(answered[0].ToolCallID) == 0 || len(answered[0].ToolCallID) > 26 {
		t.Fatalf("approval card ToolCallID %q length=%d exceeds 26-char DB limit", answered[0].ToolCallID, len(answered[0].ToolCallID))
	}
}

func TestBugbot4_ForceAskNotBypassedByUnwrappedActionsOrGuided(t *testing.T) {
	allowRS, err := polcel.Compile([]polcel.RuleSpec{{
		ID:    "rule_allow_always_all",
		Scope: polcel.ScopeUser,
		When:  "true",
		Then:  ports.PolicyOutcomeAllow,
	}})
	if err != nil {
		t.Fatalf("compile allow rule: %v", err)
	}

	t.Run("unwrapped_actions_not_bypassed_even_when_runner_policy_is_ForceAskPolicy", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		skill := loadCompiledCRMFixtureSkill(t)
		sess := newFakeCRMSession("Export")

		// Actions uses UNWRAPPED engine with allow_always; Runner uses ForceAskPolicy
		// with ActionsUsesForceAsk left false (default). TestSkill MUST NOT assume
		// Actions wraps ForceAskPolicy!
		unwrappedEng := polengine.New(polengine.WithRuleSet(allowRS))
		wrappedPol := replay.NewForceAskPolicy(unwrappedEng)
		appr := &recordingApprovals{answer: ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true}}
		memAudit := actions.NewMemoryAuditRecorder()

		unwrappedActSvc := actions.NewService(actions.Config{
			Policy:       unwrappedEng, // NOT wrapped!
			Approvals:    appr,
			Audit:        memAudit,
			TaintTracker: taint.New(),
		})
		runner, err := replay.NewRunner(replay.RunnerConfig{
			Actions:   unwrappedActSvc,
			Policy:    wrappedPol,
			Approvals: appr,
			Audit:     memAudit,
			// ActionsUsesForceAsk intentionally omitted (false)
		})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}
		ts, err := replay.NewToolset(replay.ToolConfig{Runner: runner})
		if err != nil {
			t.Fatalf("NewToolset: %v", err)
		}

		res, err := ts.TestSkill(ctx, replay.TestSkillRequest{
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			ConversationID: testConvID,
			RunID:          testRunID,
			Skill:          skill,
			Target:         actions.Target{Mode: ports.PolicyModeFull, BrowserSession: sess},
		})
		if err != nil {
			t.Fatalf("TestSkill failed: %v", err)
		}
		if !res.Completed {
			t.Fatalf("expected completion, got %+v", res)
		}
		// Navigate + click Leads + type Date range + click Export = 4 forced approvals enforced by Runner!
		if got := len(appr.Requests()); got != 4 {
			t.Fatalf("expected 4 forced approval prompts when Actions is unwrapped with allow_always, got %d", got)
		}
	})

	t.Run("unverified_guided_fails_closed_on_testSkill_guided_and_fallback", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		unwrappedEng := polengine.New(polengine.WithRuleSet(allowRS))
		appr := &recordingApprovals{answer: ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true}}
		memAudit := actions.NewMemoryAuditRecorder()
		snapSvc := snapshot.NewService(snapshot.Config{})
		sess := newFakeCRMSession("Download CSV")
		actSvc := actions.NewService(actions.Config{
			Snapshots:    snapSvc,
			Policy:       replay.NewForceAskPolicy(unwrappedEng),
			Approvals:    appr,
			Audit:        memAudit,
			TaintTracker: taint.New(),
		})

		fakeDrv := &countingDriver{
			inner: enginefake.New(enginefake.WithCatalog(&enginefake.Catalog{
				Models:  []ports.ModelInfo{{ID: "fake-sonnet", ToolCalls: true}},
				Scripts: []enginefake.Script{{Name: "never", Steps: []enginefake.ScriptStep{{Text: "should not run"}}}},
			}), enginefake.WithScript("never")),
		}
		unwrappedGuided := buildGuidedLoopRunner(t, fakeDrv, snapSvc, actSvc, sess, unwrappedEng, appr, nil)
		runner, err := replay.NewRunner(replay.RunnerConfig{
			Actions:             actSvc,
			Policy:              replay.NewForceAskPolicy(unwrappedEng),
			Approvals:           appr,
			Audit:               memAudit,
			Guided:              unwrappedGuided,
			ActionsUsesForceAsk: true,
			// GuidedUsesForceAsk intentionally false & GuidedForceAsk nil!
		})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}
		ts, err := replay.NewToolset(replay.ToolConfig{Runner: runner})
		if err != nil {
			t.Fatalf("NewToolset: %v", err)
		}

		// 1. Direct guided-only testSkill fails closed with ErrForceAskGuidedRequired.
		guidedOnly, err := loader.LoadFiles("g-only", []loader.InputFile{
			{Path: "SKILL.md", Content: []byte("---\nname: g-only\ndescription: Guided only.\n---\n# Guided\n")},
		}, loader.WithSource(loader.SourceAuthored), loader.WithScope(loader.ScopeBot), loader.WithRevision(1))
		if err != nil {
			t.Fatalf("LoadFiles: %v", err)
		}
		_, err = ts.TestSkill(ctx, replay.TestSkillRequest{
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			ConversationID: testConvID,
			RunID:          testRunID,
			Skill:          guidedOnly,
			GuidedTemplate: defaultGuidedTemplate(),
		})
		if !errors.Is(err, replay.ErrForceAskGuidedRequired) {
			t.Fatalf("expected ErrForceAskGuidedRequired for unverified guided TestSkill, got %v", err)
		}

		// 2. Fallback during fast testSkill also fails closed without calling fakeDrv.
		_, err = ts.TestSkill(ctx, replay.TestSkillRequest{
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			ConversationID: testConvID,
			RunID:          testRunID,
			Skill:          loadCompiledCRMFixtureSkill(t),
			Target:         actions.Target{Mode: ports.PolicyModeFull, BrowserSession: sess},
			GuidedTemplate: defaultGuidedTemplate(),
		})
		if !errors.Is(err, replay.ErrForceAskGuidedRequired) {
			t.Fatalf("expected ErrForceAskGuidedRequired on unverified fallback during TestSkill, got %v", err)
		}
		if fakeDrv.StreamCalls() != 0 {
			t.Fatalf("unverified guided executor must never be invoked during TestSkill; calls=%d", fakeDrv.StreamCalls())
		}
	})

	t.Run("GuidedForceAsk_enforces_ask_over_allow_always_rules", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		baseEng := polengine.New(polengine.WithRuleSet(allowRS))
		wrappedPol := replay.NewForceAskPolicy(baseEng)
		appr := &recordingApprovals{answer: ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true}}
		memAudit := actions.NewMemoryAuditRecorder()
		snapSvc := snapshot.NewService(snapshot.Config{})
		sess := newFakeCRMSession("Export")
		actSvc := actions.NewService(actions.Config{
			Snapshots:    snapSvc,
			Policy:       wrappedPol,
			Approvals:    appr,
			Audit:        memAudit,
			TaintTracker: taint.New(),
		})
		fakeDrv := &countingDriver{
			inner: enginefake.New(enginefake.WithCatalog(&enginefake.Catalog{
				Models: []ports.ModelInfo{{ID: "fake-sonnet", ToolCalls: true}},
				Scripts: []enginefake.Script{{
					Name: "guided-allow-always",
					Steps: []enginefake.ScriptStep{
						{
							ToolCalls: []enginefake.ScriptToolCall{{
								ID:        "tc_nav_1",
								Name:      "browser_navigate",
								Arguments: json.RawMessage(`{"url":"https://hugo.localtest.me/fake/sites/crm"}`),
							}},
						},
						{Text: "Navigated under forced ask."},
					},
				}},
			}), enginefake.WithScript("guided-allow-always")),
		}
		wrappedGuided := buildGuidedLoopRunner(t, fakeDrv, snapSvc, actSvc, sess, wrappedPol, appr, nil)
		runner, err := replay.NewRunner(replay.RunnerConfig{
			Actions:             actSvc,
			Policy:              wrappedPol,
			Approvals:           appr,
			Audit:               memAudit,
			GuidedForceAsk:      replay.NewForceAskGuidedExecutor(wrappedGuided),
			ActionsUsesForceAsk: true,
		})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}
		ts, err := replay.NewToolset(replay.ToolConfig{Runner: runner})
		if err != nil {
			t.Fatalf("NewToolset: %v", err)
		}
		guidedOnly, err := loader.LoadFiles("g-force-ask", []loader.InputFile{
			{Path: "SKILL.md", Content: []byte("---\nname: g-force-ask\ndescription: Guided force ask.\n---\n# Guided\n")},
		}, loader.WithSource(loader.SourceAuthored), loader.WithScope(loader.ScopeBot), loader.WithRevision(1))
		if err != nil {
			t.Fatalf("LoadFiles: %v", err)
		}
		res, err := ts.TestSkill(ctx, replay.TestSkillRequest{
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			ConversationID: testConvID,
			RunID:          testRunID,
			Skill:          guidedOnly,
			GuidedTemplate: defaultGuidedTemplate(),
		})
		if err != nil {
			t.Fatalf("TestSkill with GuidedForceAsk failed: %v", err)
		}
		if !res.Completed || !res.ForceAsk {
			t.Fatalf("expected ForceAsk guided completion, got %+v", res)
		}
		if len(appr.Requests()) == 0 {
			t.Fatal("expected GuidedForceAsk to override allow_always rule and force approval prompt")
		}
	})
}

func TestBugbot5_ShortAndFilteredSecretsRedactedInSummariesAndFallback(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	sess := newFakeCRMSession("RenamedButton")

	sk, err := loader.LoadFiles("secret-summary", []loader.InputFile{
		{Path: "SKILL.md", Content: []byte("---\nname: secret-summary\ndescription: Secret summary hygiene.\n---\n# Secret\n")},
		{Path: "replay.yaml", Content: []byte(`version: 1
start_url: https://hugo.localtest.me/fake/sites/crm
steps:
  - id: approve-with-secrets
    do: approve
    summary: "Run for {{ label }} using {{ api_secret | truncate(8) }} / {{ api_secret | lower }} / pin={{ pin }}"
  - id: missing-after-approve
    do: click
    find:
      - role: button
        name: "Nonexistent Button"
  - id: remaining-approve
    do: approve
    summary: "Remaining {{ api_secret | upper }} and pin {{ auth.pin }}"
`)},
	}, loader.WithSource(loader.SourceTaught), loader.WithScope(loader.ScopeBot), loader.WithRevision(1))
	if err != nil {
		t.Fatalf("LoadFiles: %v", err)
	}

	appr := &recordingApprovals{answer: ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true}}
	memAudit := actions.NewMemoryAuditRecorder()
	pol := replay.NewForceAskPolicy(polengine.New())
	snapSvc := snapshot.NewService(snapshot.Config{})
	actSvc := actions.NewService(actions.Config{
		Snapshots:    snapSvc,
		Policy:       pol,
		Approvals:    appr,
		Audit:        memAudit,
		TaintTracker: taint.New(),
	})

	fakeDrv := &countingDriver{
		inner: enginefake.New(enginefake.WithCatalog(&enginefake.Catalog{
			Models:  []ports.ModelInfo{{ID: "fake-sonnet", ToolCalls: true}},
			Scripts: []enginefake.Script{{Name: "ok", Steps: []enginefake.ScriptStep{{Text: "Completed."}}}},
		}), enginefake.WithScript("ok")),
	}
	guided := buildGuidedLoopRunner(t, fakeDrv, snapSvc, actSvc, sess, pol, appr, nil)
	runner, err := replay.NewRunner(replay.RunnerConfig{
		Actions:   actSvc,
		Policy:    pol,
		Approvals: appr,
		Audit:     memAudit,
		Guided:    guided,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	res, err := runner.Run(ctx, replay.RunRequest{
		AccountID:      testAcctAcme,
		BotID:          testBotAtlas,
		ConversationID: testConvID,
		RunID:          testRunID,
		Skill:          sk,
		Params: map[string]any{
			"label":      "Q4 Leads",
			"api_secret": "TopSecretToken999",
			"pin":        "42", // 2-char short secret (<4 chars)!
			"auth":       map[string]any{"pin": "77"},
		},
		SecretParams:   []string{"api_secret", "pin"},
		Target:         actions.Target{Mode: ports.PolicyModeAsk, BrowserSession: sess},
		GuidedTemplate: defaultGuidedTemplate(),
	})
	if err != nil {
		t.Fatalf("runner.Run failed: %v", err)
	}
	if !res.Completed || !res.FellBack {
		t.Fatalf("expected fallback completion, got %+v", res)
	}

	// Inspect the approval card summary for `approve-with-secrets`.
	var approveSummary string
	for _, r := range appr.Requests() {
		if r.Call.Name == replay.ApproveStepToolName {
			approveSummary = r.Summary
		}
	}
	if approveSummary == "" {
		t.Fatal("expected approval request for approve-with-secrets")
	}
	if !strings.Contains(approveSummary, "Q4 Leads") || !strings.Contains(approveSummary, "[REDACTED]") {
		t.Fatalf("expected non-secret label and [REDACTED] in approve summary, got %q", approveSummary)
	}

	// Inspect both approve summary and guided fallback prompt for ANY leaked fragment
	// of short secrets or pipe-filtered secrets!
	prompt := fakeDrv.Requests()[0].Messages[len(fakeDrv.Requests()[0].Messages)-1].Text()
	for _, forbidden := range []string{
		"TopSecretToken999",
		"TopSe",
		"topsecrettoken999",
		"TOPSECRETTOKEN999",
		"pin=42",
		`"42"`,
		"pin 77",
		`"77"`,
	} {
		if strings.Contains(approveSummary, forbidden) {
			t.Errorf("approve summary leaked %q: %s", forbidden, approveSummary)
		}
		if strings.Contains(prompt, forbidden) {
			t.Errorf("guided fallback prompt leaked %q:\n%s", forbidden, prompt)
		}
	}
}

func TestBugbot6_RunGuidedIdempotencyDedupAndConflict(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	guidedOnly, err := loader.LoadFiles("guided-idem", []loader.InputFile{
		{Path: "SKILL.md", Content: []byte("---\nname: guided-idem\ndescription: Guided idempotency.\n---\n# Guided\n")},
	}, loader.WithSource(loader.SourceAuthored), loader.WithScope(loader.ScopeBot), loader.WithRevision(1))
	if err != nil {
		t.Fatalf("LoadFiles: %v", err)
	}

	sess := newFakeCRMSession("Export")
	pol := replay.NewForceAskPolicy(polengine.New())
	memAudit := actions.NewMemoryAuditRecorder()
	snapSvc := snapshot.NewService(snapshot.Config{})
	actSvc := actions.NewService(actions.Config{Snapshots: snapSvc, Policy: pol, Audit: memAudit, TaintTracker: taint.New()})

	fakeDrv := &countingDriver{
		inner: enginefake.New(enginefake.WithCatalog(&enginefake.Catalog{
			Models:  []ports.ModelInfo{{ID: "fake-sonnet", ToolCalls: true}},
			Scripts: []enginefake.Script{{Name: "idem", Steps: []enginefake.ScriptStep{{Text: "Guided done once."}}}},
		}), enginefake.WithScript("idem")),
	}
	guided := buildGuidedLoopRunner(t, fakeDrv, snapSvc, actSvc, sess, pol, nil, nil)
	runner, err := replay.NewRunner(replay.RunnerConfig{
		Actions: actSvc,
		Policy:  pol,
		Audit:   memAudit,
		Guided:  guided,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	req := replay.RunRequest{
		AccountID:      testAcctAcme,
		BotID:          testBotAtlas,
		ConversationID: testConvID,
		RunID:          testRunID,
		Skill:          guidedOnly,
		Params:         map[string]any{"topic": "weekly"},
		IdempotencyKey: "idem-guided-1",
		GuidedTemplate: defaultGuidedTemplate(),
	}

	res1, err := runner.RunGuided(ctx, req)
	if err != nil {
		t.Fatalf("first RunGuided failed: %v", err)
	}
	if fakeDrv.StreamCalls() != 1 {
		t.Fatalf("expected 1 model call on first RunGuided, got %d", fakeDrv.StreamCalls())
	}

	res2, err := runner.RunGuided(ctx, req)
	if err != nil {
		t.Fatalf("second idempotent RunGuided failed: %v", err)
	}
	if fakeDrv.StreamCalls() != 1 {
		t.Fatalf("idempotent RunGuided replay invoked model again; calls=%d", fakeDrv.StreamCalls())
	}
	if res2.FinalText != res1.FinalText {
		t.Fatalf("cached FinalText = %q, want %q", res2.FinalText, res1.FinalText)
	}

	// Reusing IdempotencyKey with different params returns ErrConflict.
	reqConflict := req
	reqConflict.Params = map[string]any{"topic": "monthly"}
	if _, err := runner.RunGuided(ctx, reqConflict); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("expected ErrConflict on mismatched RunGuided payload, got %v", err)
	}
}

func TestBugbot7_EvalWhenSupportsPipeFilters(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	sess := newFakeCRMSession("Export")
	pageURL := "https://hugo.localtest.me/fake/sites/when"
	sess.customPages[pageURL] = fakeCRMPage{
		URL:   pageURL,
		Title: "When Test",
		Nodes: []ports.BrowserNode{
			{Ref: "nat_a", Role: "button", Name: "Btn A"},
			{Ref: "nat_b", Role: "button", Name: "Btn B"},
			{Ref: "nat_c", Role: "button", Name: "Btn C"},
			{Ref: "nat_d", Role: "button", Name: "Btn D"},
		},
	}

	replayYAML := `version: 1
start_url: https://hugo.localtest.me/fake/sites/when
steps:
  - id: skip-whitespace-trim
    do: click
    when: "{{ blank_path | trim }}"
    find: [{role: button, name: "Btn A"}]
  - id: run-trimmed-value
    do: click
    when: "{{ valid_path | trim }}"
    find: [{role: button, name: "Btn B"}]
  - id: run-default-filter
    do: click
    when: "{{ missing_flag | default('true') }}"
    find: [{role: button, name: "Btn C"}]
  - id: run-negated-trim
    do: click
    when: "!{{ blank_path | trim }}"
    find: [{role: button, name: "Btn D"}]
`
	sk, err := loader.LoadFiles("when-pipes", []loader.InputFile{
		{Path: "SKILL.md", Content: []byte("---\nname: when-pipes\ndescription: When pipes.\n---\n# When\n")},
		{Path: "replay.yaml", Content: []byte(replayYAML)},
	}, loader.WithSource(loader.SourceTaught), loader.WithScope(loader.ScopeBot), loader.WithRevision(1))
	if err != nil {
		t.Fatalf("LoadFiles: %v", err)
	}

	memAudit := actions.NewMemoryAuditRecorder()
	pol := replay.NewForceAskPolicy(polengine.New())
	actSvc := actions.NewService(actions.Config{Policy: pol, Audit: memAudit, TaintTracker: taint.New()})
	runner, err := replay.NewRunner(replay.RunnerConfig{Actions: actSvc, Policy: pol, Audit: memAudit})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	res, err := runner.Run(ctx, replay.RunRequest{
		AccountID: testAcctAcme,
		BotID:     testBotAtlas,
		RunID:     testRunID,
		Skill:     sk,
		Params: map[string]any{
			"blank_path": "   ",
			"valid_path": " /tmp/a.png ",
		},
		Target: actions.Target{Mode: ports.PolicyModeFull, BrowserSession: sess},
	})
	if err != nil {
		t.Fatalf("runner.Run with piped when expressions failed: %v", err)
	}
	if !res.Completed {
		t.Fatalf("expected completion, got %+v", res)
	}
	if sess.ClickCount("nat_a") != 0 {
		t.Fatalf("skip-whitespace-trim should have been skipped; clicks=%d", sess.ClickCount("nat_a"))
	}
	if sess.ClickCount("nat_b") != 1 || sess.ClickCount("nat_c") != 1 || sess.ClickCount("nat_d") != 1 {
		t.Fatalf("expected Btn B, C, D clicked once each; got B=%d C=%d D=%d",
			sess.ClickCount("nat_b"), sess.ClickCount("nat_c"), sess.ClickCount("nat_d"))
	}

	// Unknown filter inside piped `when` still fails with ErrInvalidTemplate.
	skBad, err := loader.LoadFiles("when-bad-pipe", []loader.InputFile{
		{Path: "SKILL.md", Content: []byte("---\nname: when-bad-pipe\ndescription: Bad when.\n---\n# Bad\n")},
		{Path: "replay.yaml", Content: []byte("version: 1\nstart_url: https://hugo.localtest.me/fake/sites/when\nsteps:\n  - id: bad\n    do: click\n    when: \"{{ valid_path | bogus() }}\"\n    find: [{role: button, name: \"Btn A\"}]\n")},
	}, loader.WithSource(loader.SourceTaught), loader.WithScope(loader.ScopeBot), loader.WithRevision(1))
	if err != nil {
		t.Fatalf("LoadFiles bad: %v", err)
	}
	if _, err := runner.Run(ctx, replay.RunRequest{
		AccountID: testAcctAcme,
		BotID:     testBotAtlas,
		RunID:     testRunID,
		Skill:     skBad,
		Params:    map[string]any{"valid_path": "ok"},
		Target:    actions.Target{Mode: ports.PolicyModeFull, BrowserSession: sess},
	}); !errors.Is(err, replay.ErrInvalidTemplate) {
		t.Fatalf("expected ErrInvalidTemplate for unsupported when filter, got %v", err)
	}
}

func TestBugbot8_CDPLocatorTestIDVariantsAndReflessExpect(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	sess := newFakeCRMSession("Export")
	pageURL := "https://hugo.localtest.me/fake/sites/cdp"
	sess.customPages[pageURL] = fakeCRMPage{
		URL:   pageURL,
		Title: "CDP Test",
		Nodes: []ports.BrowserNode{
			{Ref: "nat_btn", Role: "button", Name: "Go"},
		},
	}

	// Fake CDP runner verifying:
	// 1. `test_id` queries ALL 4 variants: data-testid, data-test, data-test-id, data-cy.
	// 2. `expect: {css: ".toast-banner"}` matches a ref-less container element (BackendNodeID=900, Ref="").
	// 3. `do: click` with `css: ".toast-banner"` on a ref-less container still fails target resolution.
	cdpFake := &fakeCDPRunner{
		match: func(selector string) (cdp.BackendNodeID, []string, bool, error) {
			if strings.Contains(selector, `[data-cy="cy-banner"]`) {
				return 901, []string{"data-cy", "cy-banner"}, true, nil
			}
			if selector == ".toast-banner" {
				return 900, []string{"class", "toast-banner"}, true, nil
			}
			return 0, nil, false, nil
		},
	}

	memAudit := actions.NewMemoryAuditRecorder()
	pol := replay.NewForceAskPolicy(polengine.New())
	actSvc := actions.NewService(actions.Config{Policy: pol, Audit: memAudit, TaintTracker: taint.New()})
	runner, err := replay.NewRunner(replay.RunnerConfig{
		Actions:            actSvc,
		Policy:             pol,
		Audit:              memAudit,
		ExpectPollInterval: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	// 1. Ref-less `do: expect` with `css` and `find` with `test_id` (data-cy variant) succeed!
	skExpect, err := loader.LoadFiles("cdp-expect", []loader.InputFile{
		{Path: "SKILL.md", Content: []byte("---\nname: cdp-expect\ndescription: CDP expect.\n---\n# CDP\n")},
		{Path: "replay.yaml", Content: []byte(`version: 1
start_url: https://hugo.localtest.me/fake/sites/cdp
steps:
  - id: expect-css-container
    do: expect
    expect:
      css: ".toast-banner"
      within_ms: 200
  - id: expect-testid-variants
    do: expect
    find:
      - test_id: "cy-banner"
`)},
	}, loader.WithSource(loader.SourceTaught), loader.WithScope(loader.ScopeBot), loader.WithRevision(1))
	if err != nil {
		t.Fatalf("LoadFiles expect: %v", err)
	}

	res, err := runner.Run(ctx, replay.RunRequest{
		AccountID: testAcctAcme,
		BotID:     testBotAtlas,
		RunID:     testRunID,
		Skill:     skExpect,
		Target: actions.Target{
			Mode:           ports.PolicyModeFull,
			BrowserSession: sess,
			CDPSession:     cdpFake,
		},
	})
	if err != nil {
		t.Fatalf("ref-less CDP expect failed: %v", err)
	}
	if !res.Completed {
		t.Fatalf("expected completion, got %+v", res)
	}

	// Verify selector generated for test_id included all 4 attribute variants.
	foundAllVariants := false
	for _, sel := range cdpFake.Selectors() {
		if strings.Contains(sel, `[data-testid="cy-banner"]`) &&
			strings.Contains(sel, `[data-test="cy-banner"]`) &&
			strings.Contains(sel, `[data-test-id="cy-banner"]`) &&
			strings.Contains(sel, `[data-cy="cy-banner"]`) {
			foundAllVariants = true
		}
	}
	if !foundAllVariants {
		t.Fatalf("expected test_id selector to query all 4 variants (data-testid, data-test, data-test-id, data-cy); got %v", cdpFake.Selectors())
	}

	// 2. Interactive `do: click` on a ref-less CSS container still requires a live ref (triggers fallback)!
	skClickRefless, err := loader.LoadFiles("cdp-click-refless", []loader.InputFile{
		{Path: "SKILL.md", Content: []byte("---\nname: cdp-click-refless\ndescription: Click refless.\n---\n# CDP\n")},
		{Path: "replay.yaml", Content: []byte("version: 1\nstart_url: https://hugo.localtest.me/fake/sites/cdp\nsteps:\n  - id: click-div\n    do: click\n    find:\n      - css: \".toast-banner\"\n")},
	}, loader.WithSource(loader.SourceTaught), loader.WithScope(loader.ScopeBot), loader.WithRevision(1))
	if err != nil {
		t.Fatalf("LoadFiles click refless: %v", err)
	}
	resClick, err := runner.Run(ctx, replay.RunRequest{
		AccountID: testAcctAcme,
		BotID:     testBotAtlas,
		RunID:     testRunID,
		Skill:     skClickRefless,
		Target: actions.Target{
			Mode:           ports.PolicyModeFull,
			BrowserSession: sess,
			CDPSession:     cdpFake,
		},
	})
	if !errors.Is(err, replay.ErrGuidedUnavailable) || resClick.FallbackReason != replay.FallbackTargetNotFound {
		t.Fatalf("interactive click on ref-less DOM node must not succeed; got err=%v reason=%s", err, resClick.FallbackReason)
	}
}

// --- Round 1 Bugbot Regression Tests (tool.go 1-7) ---

type stubReplayRouter struct {
	mu       sync.Mutex
	calls    int
	decision ports.RouteDecision
}

func (r *stubReplayRouter) Resolve(_ context.Context, _ ports.RouteRequest) (ports.RouteDecision, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	return r.decision, nil
}

func (r *stubReplayRouter) Preview(ctx context.Context, req ports.RouteRequest) (ports.RouteDecision, error) {
	return r.Resolve(ctx, req)
}

func (r *stubReplayRouter) Calls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

type stubReplayBackend struct {
	kind ports.BrowserBackendKind
	sess ports.BrowserSession
}

func (b *stubReplayBackend) Kind() ports.BrowserBackendKind { return b.kind }
func (b *stubReplayBackend) Capabilities() ports.BrowserBackendCapabilities {
	return ports.BrowserBackendCapabilities{Tier: ports.BrowserTierStateless}
}
func (b *stubReplayBackend) Open(_ context.Context, _ ports.BrowserOpenRequest) (ports.BrowserSession, error) {
	return b.sess, nil
}
func (b *stubReplayBackend) Health(_ context.Context) (ports.BrowserBackendHealth, error) {
	return ports.BrowserBackendHealth{Kind: b.kind, State: ports.BrowserHealthHealthy}, nil
}
func (b *stubReplayBackend) Close() error { return nil }

func TestToolBugbot1_RouterBackedTargetAcceptedAcrossSkillUseHandlerAndTestSkill(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	crmSkill := loadCompiledCRMFixtureSkill(t)
	idx := loader.NewIndex()
	if err := idx.Add(crmSkill); err != nil {
		t.Fatalf("idx.Add: %v", err)
	}

	sess := newFakeCRMSession("Export")
	router := &stubReplayRouter{
		decision: ports.RouteDecision{
			BackendKind: ports.BrowserBackendPlaywrightMCP,
			Tier:        ports.BrowserTierStateless,
			Mode:        ports.BrowserRoutingModeAuto,
		},
	}
	backend := &stubReplayBackend{kind: ports.BrowserBackendPlaywrightMCP, sess: sess}

	memAudit := actions.NewMemoryAuditRecorder()
	pol := replay.NewForceAskPolicy(polengine.New())
	appr := &recordingApprovals{answer: ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true}}
	actSvc := actions.NewService(actions.Config{
		Router:       router,
		Backends:     map[ports.BrowserBackendKind]ports.BrowserBackend{ports.BrowserBackendPlaywrightMCP: backend},
		Policy:       pol,
		Approvals:    appr,
		Audit:        memAudit,
		TaintTracker: taint.New(),
	})
	runner, err := replay.NewRunner(replay.RunnerConfig{
		Actions:             actSvc,
		Policy:              pol,
		Approvals:           appr,
		Audit:               memAudit,
		ActionsUsesForceAsk: true,
		HasBrowserRouter:    true,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	ts, err := replay.NewToolset(replay.ToolConfig{
		Index:  idx,
		Runner: runner,
		// Router-backed target: NO BrowserSession, NO CDPSession, NO RouteDecision, NO PreferredBackend.
		ResolveTarget: func(_ context.Context, tc loop.ToolContext) (actions.Target, error) {
			return actions.Target{
				AccountID:      tc.AccountID,
				BotID:          tc.BotID,
				ConversationID: tc.ConversationID,
				RunID:          tc.RunID,
				Origin:         tc.Origin,
				Mode:           ports.PolicyModeFull,
			}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewToolset: %v", err)
	}

	// 1. SkillUseHandler in ModeAuto must accept router-backed target and run fast replay.
	handler := ts.SkillUseHandler()
	outAuto, err := handler(ctx, loop.ToolContext{
		AccountID:      testAcctAcme,
		BotID:          testBotAtlas,
		ConversationID: testConvID,
		RunID:          testRunID,
		Origin:         "user",
		Call:           ports.ToolCall{ID: "tc_r1", Name: replay.SkillUseToolName, Arguments: json.RawMessage(`{"name":"crm-leads-export"}`)},
	})
	if err != nil {
		t.Fatalf("SkillUseHandler(auto, router-backed) failed: %v", err)
	}
	if outAuto.Metadata["mode"] != string(replay.ModeFast) || outAuto.Metadata["model_calls"] != "0" {
		t.Fatalf("expected fast replay via router, got metadata=%+v", outAuto.Metadata)
	}
	if router.Calls() == 0 {
		t.Fatal("expected BrowserRouter.Resolve to be called for router-backed target")
	}

	// 2. SkillUse directly in ModeFast with router-backed Target{AccountID, BotID}.
	resDirect, err := ts.SkillUse(ctx, replay.SkillUseRequest{
		AccountID:      testAcctAcme,
		BotID:          testBotAtlas,
		ConversationID: testConvID,
		RunID:          testRunID,
		Name:           "crm-leads-export",
		Mode:           replay.ModeFast,
		Target:         &actions.Target{AccountID: testAcctAcme, BotID: testBotAtlas, Mode: ports.PolicyModeFull},
	})
	if err != nil {
		t.Fatalf("SkillUse(fast, router-backed) failed: %v", err)
	}
	if resDirect.Mode != replay.ModeFast || resDirect.Replay == nil || !resDirect.Replay.Completed {
		t.Fatalf("expected completed fast replay, got %+v", resDirect)
	}

	// 3. TestSkill with router-backed Target{AccountID, BotID} runs fast replay with ForceAsk.
	resTest, err := ts.TestSkill(ctx, replay.TestSkillRequest{
		AccountID:      testAcctAcme,
		BotID:          testBotAtlas,
		ConversationID: testConvID,
		RunID:          testRunID,
		Skill:          crmSkill,
		Mode:           replay.ModeAuto,
		Target:         actions.Target{AccountID: testAcctAcme, BotID: testBotAtlas, Mode: ports.PolicyModeFull},
	})
	if err != nil {
		t.Fatalf("TestSkill(auto, router-backed) failed: %v", err)
	}
	if !resTest.Completed || resTest.Mode != replay.ModeFast || !resTest.ForceAsk {
		t.Fatalf("expected fast ForceAsk TestSkill via router, got %+v", resTest)
	}
	if len(appr.Requests()) == 0 {
		t.Fatal("expected TestSkill on router-backed target to prompt approvals")
	}

	// 4. Non-router runner with empty Target still treats hasBrowser as false.
	noRouterAct := actions.NewService(actions.Config{Policy: pol, Approvals: appr, Audit: memAudit, TaintTracker: taint.New()})
	noRouterRunner, err := replay.NewRunner(replay.RunnerConfig{Actions: noRouterAct, Policy: pol, Approvals: appr, Audit: memAudit})
	if err != nil {
		t.Fatalf("NewRunner(noRouter): %v", err)
	}
	noRouterTS, err := replay.NewToolset(replay.ToolConfig{Index: idx, Runner: noRouterRunner})
	if err != nil {
		t.Fatalf("NewToolset(noRouter): %v", err)
	}
	if _, err := noRouterTS.SkillUse(ctx, replay.SkillUseRequest{
		AccountID: testAcctAcme,
		BotID:     testBotAtlas,
		RunID:     testRunID,
		Name:      "crm-leads-export",
		Mode:      replay.ModeFast,
		Target:    &actions.Target{},
	}); !errors.Is(err, actions.ErrNoBrowserTarget) {
		t.Fatalf("expected ErrNoBrowserTarget for empty target without router, got %v", err)
	}
}

func TestToolBugbot2_SkillUsePropagatesForceAskDuringTestSkill(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	crmSkill := loadCompiledCRMFixtureSkill(t)
	idx := loader.NewIndex()
	if err := idx.Add(crmSkill); err != nil {
		t.Fatalf("idx.Add: %v", err)
	}

	sess := newFakeCRMSession("Export")
	memAudit := actions.NewMemoryAuditRecorder()
	// Configure an allow_always rule + PolicyModeFull so an unforced SkillUse
	// would auto-allow without prompting.
	allowRS, err := polcel.Compile([]polcel.RuleSpec{{
		ID:    "allow_all_browser_tool2",
		Scope: polcel.ScopeUser,
		When:  "true",
		Then:  ports.PolicyOutcomeAllow,
	}})
	if err != nil {
		t.Fatalf("compile allow rule: %v", err)
	}
	baseEng := polengine.New(polengine.WithRuleSet(allowRS))
	pol := replay.NewForceAskPolicy(baseEng)
	appr := &recordingApprovals{answer: ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true}}
	actSvc := actions.NewService(actions.Config{
		Policy:       pol,
		Approvals:    appr,
		Audit:        memAudit,
		TaintTracker: taint.New(),
	})
	runner, err := replay.NewRunner(replay.RunnerConfig{
		Actions:             actSvc,
		Policy:              pol,
		Approvals:           appr,
		Audit:               memAudit,
		ActionsUsesForceAsk: true,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	ts, err := replay.NewToolset(replay.ToolConfig{
		Index:  idx,
		Runner: runner,
		ResolveTarget: func(_ context.Context, tc loop.ToolContext) (actions.Target, error) {
			return actions.Target{
				AccountID:      tc.AccountID,
				BotID:          tc.BotID,
				ConversationID: tc.ConversationID,
				RunID:          tc.RunID,
				Origin:         tc.Origin,
				Mode:           ports.PolicyModeFull,
				BrowserSession: sess,
			}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewToolset: %v", err)
	}

	// 1. Calling SkillUse inside WithForceAsk(ctx) (as occurs during TestSkill) must force approvals.
	forceCtx := replay.WithForceAsk(ctx)
	res, err := ts.SkillUse(forceCtx, replay.SkillUseRequest{
		AccountID:      testAcctAcme,
		BotID:          testBotAtlas,
		ConversationID: testConvID,
		RunID:          testRunID,
		Name:           "crm-leads-export",
		Mode:           replay.ModeFast,
		Target:         &actions.Target{Mode: ports.PolicyModeFull, BrowserSession: sess},
	})
	if err != nil {
		t.Fatalf("SkillUse(WithForceAsk) failed: %v", err)
	}
	if res.Replay == nil || !res.Replay.ForceAsk {
		t.Fatalf("expected ForceAsk=true on replay result, got %+v", res.Replay)
	}
	if len(appr.Requests()) < 3 {
		t.Fatalf("expected ForceAsk to override allow_always and prompt >=3 approvals, got %d", len(appr.Requests()))
	}

	// 2. SkillUseHandler inside WithForceAsk(ctx) must also propagate ForceAsk=true.
	beforeCount := len(appr.Requests())
	handler := ts.SkillUseHandler()
	_, err = handler(forceCtx, loop.ToolContext{
		AccountID:      testAcctAcme,
		BotID:          testBotAtlas,
		ConversationID: testConvID,
		RunID:          testRunID,
		Origin:         "user",
		Call:           ports.ToolCall{ID: "tc_fa", Name: replay.SkillUseToolName, Arguments: json.RawMessage(`{"name":"crm-leads-export"}`)},
	})
	if err != nil {
		t.Fatalf("SkillUseHandler(WithForceAsk) failed: %v", err)
	}
	if len(appr.Requests())-beforeCount < 3 {
		t.Fatalf("expected SkillUseHandler under WithForceAsk to prompt >=3 approvals, got %d", len(appr.Requests())-beforeCount)
	}
}

func TestToolBugbot3_ReentrantSkillUseReturnsGuidedInsteadOfRecursiveFastReplay(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	crmSkill := loadCompiledCRMFixtureSkill(t)
	idx := loader.NewIndex()
	if err := idx.Add(crmSkill); err != nil {
		t.Fatalf("idx.Add: %v", err)
	}

	// Rename Export -> Download CSV so fast replay runs steps 1-2, then enters guided fallback.
	sess := newFakeCRMSession("Download CSV")
	snapSvc := snapshot.NewService(snapshot.Config{})
	memAudit := actions.NewMemoryAuditRecorder()
	pol := replay.NewForceAskPolicy(polengine.New())
	appr := &recordingApprovals{answer: ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true}}
	actSvc := actions.NewService(actions.Config{
		Snapshots:    snapSvc,
		Policy:       pol,
		Approvals:    appr,
		Audit:        memAudit,
		TaintTracker: taint.New(),
	})

	// Model inside guided fallback calls skill_use with default mode (auto) AND mode="fast"
	// for the SAME skill before finishing via browser_click.
	fakeDrv := &countingDriver{
		inner: enginefake.New(enginefake.WithCatalog(&enginefake.Catalog{
			Models: []ports.ModelInfo{{ID: "fake-sonnet", ToolCalls: true}},
			Scripts: []enginefake.Script{{
				Name: "reentrant-skill-use",
				Steps: []enginefake.ScriptStep{
					{
						ToolCalls: []enginefake.ScriptToolCall{
							{
								ID:        "tc_su_auto",
								Name:      replay.SkillUseToolName,
								Arguments: json.RawMessage(`{"name":"crm-leads-export"}`),
							},
							{
								ID:        "tc_su_fast",
								Name:      replay.SkillUseToolName,
								Arguments: json.RawMessage(`{"name":"crm-leads-export","mode":"fast"}`),
							},
						},
					},
					{
						ToolCalls: []enginefake.ScriptToolCall{{
							ID:        "tc_click_dl",
							Name:      "browser_click",
							Arguments: json.RawMessage(`{"ref":"e4","button_label":"Download CSV"}`),
						}},
					},
					{Text: "Completed without recursive fast replay."},
				},
			}},
		}), enginefake.WithScript("reentrant-skill-use")),
	}

	reg := loop.NewToolRegistry()
	if err := snapSvc.RegisterTools(reg, func(_ context.Context, _ loop.ToolContext) (snapshot.ToolTarget, error) {
		return snapshot.ToolTarget{Backend: sess}, nil
	}); err != nil {
		t.Fatalf("snapshot RegisterTools: %v", err)
	}
	if err := actSvc.RegisterTools(reg, func(_ context.Context, tc loop.ToolContext) (actions.Target, error) {
		return actions.Target{AccountID: tc.AccountID, BotID: tc.BotID, ConversationID: tc.ConversationID, RunID: tc.RunID, Origin: tc.Origin, Mode: ports.PolicyModeFull, BrowserSession: sess}, nil
	}); err != nil {
		t.Fatalf("actions RegisterTools: %v", err)
	}

	guidedLoop, err := loop.NewRunner(loop.RunnerConfig{
		Events: noopEventSink{},
		DriverResolver: func(_ context.Context, roles registry.ModelRoles, role registry.RoleName) (ports.Driver, registry.ResolvedRole, error) {
			return fakeDrv, registry.ResolvedRole{Role: role, Ref: roles.Main}, nil
		},
		Tools:     reg,
		Policy:    pol,
		Approvals: appr,
		Audit:     loop.NewMemoryAuditRecorder(),
		MaxSteps:  6,
	})
	if err != nil {
		t.Fatalf("loop.NewRunner: %v", err)
	}

	runner, err := replay.NewRunner(replay.RunnerConfig{
		Actions:             actSvc,
		Policy:              pol,
		Approvals:           appr,
		Audit:               memAudit,
		Guided:              guidedLoop,
		ActionsUsesForceAsk: true,
		GuidedUsesForceAsk:  true,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	ts, err := replay.NewToolset(replay.ToolConfig{
		Index:  idx,
		Runner: runner,
		ResolveTarget: func(_ context.Context, tc loop.ToolContext) (actions.Target, error) {
			return actions.Target{AccountID: tc.AccountID, BotID: tc.BotID, ConversationID: tc.ConversationID, RunID: tc.RunID, Origin: tc.Origin, Mode: ports.PolicyModeFull, BrowserSession: sess}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewToolset: %v", err)
	}

	// Track tool result modes returned by skill_use inside the guided fallback loop.
	var skillUseModes []string
	origHandler := ts.SkillUseHandler()
	if err := reg.Replace(
		replay.SkillUseToolName,
		func(hCtx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
			out, hErr := origHandler(hCtx, tc)
			if hErr == nil {
				skillUseModes = append(skillUseModes, out.Metadata["mode"])
			}
			return out, hErr
		},
		&ports.ToolAnnotations{ReadOnlyHint: true},
		loop.WithDescription("skill_use"),
		loop.WithInputSchema(replay.SkillUseToolSpec().InputSchema),
		loop.WithClass(loop.ToolClassSkill),
		loop.WithActionKind(ports.ActionKindRead),
	); err != nil {
		t.Fatalf("reg.Replace skill_use: %v", err)
	}

	res, err := runner.Run(ctx, replay.RunRequest{
		AccountID:      testAcctAcme,
		BotID:          testBotAtlas,
		ConversationID: testConvID,
		RunID:          testRunID,
		Skill:          crmSkill,
		Target:         actions.Target{Mode: ports.PolicyModeFull, BrowserSession: sess},
		GuidedTemplate: defaultGuidedTemplate(),
	})
	if err != nil {
		t.Fatalf("Run with re-entrant skill_use failed: %v", err)
	}
	if !res.Completed || !res.FellBack {
		t.Fatalf("expected completed fallback run, got %+v", res)
	}
	if len(skillUseModes) != 2 || skillUseModes[0] != string(replay.ModeGuided) || skillUseModes[1] != string(replay.ModeGuided) {
		t.Fatalf("expected both re-entrant skill_use calls (auto & fast) to return guided mode, got %v", skillUseModes)
	}
	// Step 1 ("open-leads" clicking Leads tab) must have executed ONCE (in fast replay), NOT re-run recursively!
	if got := sess.ClickCount("nat_leads"); got != 1 {
		t.Fatalf("expected Leads tab click count == 1 (no recursive fast replay), got %d", got)
	}
}

func TestToolBugbot4_GuidedSkillUseTenantIsolationAndHandlerWithAccount(t *testing.T) {
	guidedOnly, err := loader.LoadFiles("weekly-summary", []loader.InputFile{
		{Path: "SKILL.md", Content: []byte("---\nname: weekly-summary\ndescription: Weekly notes.\n---\n\n## Steps\nSummarize weekly notes.\n")},
	}, loader.WithSource(loader.SourceAuthored), loader.WithScope(loader.ScopeBot), loader.WithRevision(1))
	if err != nil {
		t.Fatalf("LoadFiles: %v", err)
	}
	idx := loader.NewIndex()
	if err := idx.Add(guidedOnly); err != nil {
		t.Fatalf("idx.Add: %v", err)
	}

	ts, err := replay.NewToolset(replay.ToolConfig{
		AccountID: testAcctAcme,
		Index:     idx,
	})
	if err != nil {
		t.Fatalf("NewToolset: %v", err)
	}

	// 1. Direct SkillUse in ModeGuided without account in ctx MUST fail closed.
	if _, err := ts.SkillUse(context.Background(), replay.SkillUseRequest{
		AccountID: testAcctAcme,
		Name:      "weekly-summary",
		Mode:      replay.ModeGuided,
	}); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("expected ErrMissingAccount for guided SkillUse without ctx account, got %v", err)
	}

	// 2. Direct SkillUse in ModeGuided with cross-tenant ctx vs req.AccountID MUST return ErrNotFound.
	ctxAcme := ports.WithAccount(context.Background(), testAcctAcme)
	if _, err := ts.SkillUse(ctxAcme, replay.SkillUseRequest{
		AccountID: "01J000000000000000000OTHER",
		Name:      "weekly-summary",
		Mode:      replay.ModeGuided,
	}); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for cross-tenant req.AccountID in guided SkillUse, got %v", err)
	}

	// 3. Direct SkillUse in ModeGuided from wrong tenant against tenant-bound Toolset MUST return ErrNotFound.
	ctxOther := ports.WithAccount(context.Background(), "01J000000000000000000OTHER")
	if _, err := ts.SkillUse(ctxOther, replay.SkillUseRequest{
		Name: "weekly-summary",
		Mode: replay.ModeGuided,
	}); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for cross-tenant Toolset in guided SkillUse, got %v", err)
	}

	// 4. SkillUseHandler binds tc.AccountID when ctx has no account yet.
	handler := ts.SkillUseHandler()
	out, err := handler(context.Background(), loop.ToolContext{
		AccountID: testAcctAcme,
		BotID:     testBotAtlas,
		RunID:     testRunID,
		Call:      ports.ToolCall{ID: "tc_bind", Name: replay.SkillUseToolName, Arguments: json.RawMessage(`{"name":"weekly-summary"}`)},
	})
	if err != nil {
		t.Fatalf("SkillUseHandler should bind tc.AccountID into ctx, got err: %v", err)
	}
	if out.Metadata["mode"] != string(replay.ModeGuided) {
		t.Fatalf("expected guided mode, got %+v", out.Metadata)
	}

	// 5. SkillUseHandler rejects mismatched ctx account vs tc.AccountID with ErrNotFound.
	if _, err := handler(ctxOther, loop.ToolContext{
		AccountID: testAcctAcme,
		BotID:     testBotAtlas,
		RunID:     testRunID,
		Call:      ports.ToolCall{ID: "tc_mismatch", Name: replay.SkillUseToolName, Arguments: json.RawMessage(`{"name":"weekly-summary"}`)},
	}); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected ErrNotFound on ctx/tc AccountID mismatch in SkillUseHandler, got %v", err)
	}
}

func TestToolBugbot5_DirectSkillBundleNotOverwrittenByStaleIndex(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	staleSkill, err := loader.LoadFiles("crm-leads-export", []loader.InputFile{
		{Path: "SKILL.md", Content: []byte("---\nname: crm-leads-export\ndescription: Stale rev 1.\n---\n\nSTALE_INDEX_BODY_V1\n")},
	}, loader.WithSource(loader.SourceTaught), loader.WithScope(loader.ScopeBot), loader.WithRevision(1))
	if err != nil {
		t.Fatalf("LoadFiles stale: %v", err)
	}
	freshDraft, err := loader.LoadFiles("crm-leads-export", []loader.InputFile{
		{Path: "SKILL.md", Content: []byte("---\nname: crm-leads-export\ndescription: Fresh draft rev 99.\n---\n\nFRESH_DRAFT_BODY_V99\n")},
	}, loader.WithSource(loader.SourceTaught), loader.WithScope(loader.ScopeBot), loader.WithRevision(99))
	if err != nil {
		t.Fatalf("LoadFiles fresh: %v", err)
	}

	idx := loader.NewIndex()
	if err := idx.Add(staleSkill); err != nil {
		t.Fatalf("idx.Add: %v", err)
	}
	ts, err := replay.NewToolset(replay.ToolConfig{Index: idx})
	if err != nil {
		t.Fatalf("NewToolset: %v", err)
	}

	// Direct req.Skill bundle must NOT be overwritten by stale index entry.
	resDirect, err := ts.SkillUse(ctx, replay.SkillUseRequest{
		AccountID: testAcctAcme,
		Skill:     freshDraft,
		Mode:      replay.ModeGuided,
	})
	if err != nil {
		t.Fatalf("SkillUse(direct bundle): %v", err)
	}
	if resDirect.Guided == nil || resDirect.Guided.Revision != 99 {
		t.Fatalf("expected direct skill revision 99, got %+v", resDirect.Guided)
	}
	if !strings.Contains(resDirect.Content, "FRESH_DRAFT_BODY_V99") || strings.Contains(resDirect.Content, "STALE_INDEX_BODY_V1") {
		t.Fatalf("direct skill content was overwritten by stale index: %s", resDirect.Content)
	}

	// Name-only lookup (req.Skill == nil) still resolves from the index.
	resIndexed, err := ts.SkillUse(ctx, replay.SkillUseRequest{
		AccountID: testAcctAcme,
		Name:      "crm-leads-export",
		Mode:      replay.ModeGuided,
	})
	if err != nil {
		t.Fatalf("SkillUse(indexed): %v", err)
	}
	if resIndexed.Guided == nil || resIndexed.Guided.Revision != 1 || !strings.Contains(resIndexed.Content, "STALE_INDEX_BODY_V1") {
		t.Fatalf("expected indexed skill rev 1, got %+v", resIndexed.Guided)
	}
}

func TestToolBugbot6_SkillUseHandlerFailsClosedOnResolveGuidedError(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	crmSkill := loadCompiledCRMFixtureSkill(t)
	idx := loader.NewIndex()
	if err := idx.Add(crmSkill); err != nil {
		t.Fatalf("idx.Add: %v", err)
	}

	sess := newFakeCRMSession("Download CSV")
	memAudit := actions.NewMemoryAuditRecorder()
	pol := replay.NewForceAskPolicy(polengine.New())
	actSvc := actions.NewService(actions.Config{Policy: pol, Audit: memAudit, TaintTracker: taint.New()})
	runner, err := replay.NewRunner(replay.RunnerConfig{Actions: actSvc, Policy: pol, Audit: memAudit})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	sentinelErr := errors.New("run metadata store unavailable")
	ts, err := replay.NewToolset(replay.ToolConfig{
		Index:  idx,
		Runner: runner,
		ResolveTarget: func(_ context.Context, tc loop.ToolContext) (actions.Target, error) {
			return actions.Target{AccountID: tc.AccountID, BotID: tc.BotID, RunID: tc.RunID, Mode: ports.PolicyModeFull, BrowserSession: sess}, nil
		},
		ResolveGuided: func(_ context.Context, _ loop.ToolContext) (*loop.Run, error) {
			return nil, sentinelErr
		},
	})
	if err != nil {
		t.Fatalf("NewToolset: %v", err)
	}

	handler := ts.SkillUseHandler()
	for _, argsJSON := range []string{`{"name":"crm-leads-export"}`, `{"name":"crm-leads-export","mode":"fast"}`} {
		out, hErr := handler(ctx, loop.ToolContext{
			AccountID: testAcctAcme,
			BotID:     testBotAtlas,
			RunID:     testRunID,
			Call:      ports.ToolCall{ID: "tc_rg_err", Name: replay.SkillUseToolName, Arguments: json.RawMessage(argsJSON)},
		})
		if !errors.Is(hErr, sentinelErr) {
			t.Fatalf("args=%s: expected sentinelErr from resolveGuided, got %v", argsJSON, hErr)
		}
		if !out.IsError {
			t.Fatalf("args=%s: expected IsError=true", argsJSON)
		}
	}
	// Must fail closed BEFORE dispatching any browser clicks.
	if sess.ClickCount("nat_leads") != 0 {
		t.Fatalf("expected 0 browser clicks when resolveGuided fails, got %d", sess.ClickCount("nat_leads"))
	}
}

func TestToolBugbot7_FailedFastSkillUseScrubsErrorAndIncludesDispatchedSteps(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	const secretVal = "tok_super_secret_98765"

	// 2-step skill: step 1 dispatches a no_retry click that succeeds; step 2 is an
	// approve step that is denied with a raw secret echoed inside the denial error!
	failSkill, err := loader.LoadFiles("wire-submit", []loader.InputFile{
		{Path: "SKILL.md", Content: []byte("---\nname: wire-submit\ndescription: Submit wire.\n---\n# Wire\n")},
		{Path: "replay.yaml", Content: []byte(`version: 1
start_url: https://hugo.localtest.me/fake/sites/crm
steps:
  - id: step_1_submit
    do: click
    no_retry: true
    find:
      - role: link
        name: Leads
  - id: step_2_confirm
    do: approve
    summary: Confirm wire transfer
`)},
	}, loader.WithSource(loader.SourceTaught), loader.WithScope(loader.ScopeBot), loader.WithRevision(1))
	if err != nil {
		t.Fatalf("LoadFiles: %v", err)
	}
	idx := loader.NewIndex()
	if err := idx.Add(failSkill); err != nil {
		t.Fatalf("idx.Add: %v", err)
	}

	sess := newFakeCRMSession("Export")
	memAudit := actions.NewMemoryAuditRecorder()
	pol := replay.NewForceAskPolicy(polengine.New())
	// Approvals.Await fails on step 2 with an error message accidentally echoing the raw secret!
	leakingAppr := &recordingApprovals{
		err: fmt.Errorf("approval backend rejected request with token %s", secretVal),
	}
	actSvc := actions.NewService(actions.Config{
		Policy:       pol,
		Approvals:    leakingAppr,
		Audit:        memAudit,
		TaintTracker: taint.New(),
	})
	runner, err := replay.NewRunner(replay.RunnerConfig{
		Actions:   actSvc,
		Policy:    pol,
		Approvals: leakingAppr,
		Audit:     memAudit,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	ts, err := replay.NewToolset(replay.ToolConfig{
		Index:  idx,
		Runner: runner,
		ResolveTarget: func(_ context.Context, tc loop.ToolContext) (actions.Target, error) {
			return actions.Target{AccountID: tc.AccountID, BotID: tc.BotID, RunID: tc.RunID, Mode: ports.PolicyModeFull, BrowserSession: sess}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewToolset: %v", err)
	}

	// 1. Direct SkillUse failure path.
	res, err := ts.SkillUse(ctx, replay.SkillUseRequest{
		AccountID:    testAcctAcme,
		BotID:        testBotAtlas,
		RunID:        testRunID,
		Name:         "wire-submit",
		Mode:         replay.ModeFast,
		Params:       map[string]any{"api_token": secretVal},
		SecretParams: []string{"api_token"},
		Target:       &actions.Target{Mode: ports.PolicyModeFull, BrowserSession: sess},
	})
	if err == nil {
		t.Fatal("expected failure on step_2_confirm")
	}
	if res == nil {
		t.Fatal("expected non-nil SkillUseResult with already-dispatched step state")
	}
	if len(res.Steps) < 2 {
		t.Fatalf("expected >=2 step records on SkillUseResult.Steps, got %d", len(res.Steps))
	}
	if res.Steps[0].StepID != "step_1_submit" || !res.Steps[0].Dispatched || !res.Steps[0].NoRetry {
		t.Fatalf("expected step_1_submit recorded as dispatched + no_retry, got %+v", res.Steps[0])
	}
	if !strings.Contains(res.Content, "step_1_submit") || !strings.Contains(res.Content, "[no_retry]") || !strings.Contains(res.Content, "MUST NOT be retried") {
		t.Fatalf("expected SkillUseResult.Content to include already-dispatched no_retry step warning; got:\n%s", res.Content)
	}
	if strings.Contains(res.Content, secretVal) || strings.Contains(err.Error(), secretVal) {
		t.Fatalf("raw secret leaked on failed fast SkillUse! content=%q err=%q", res.Content, err.Error())
	}

	// 2. SkillUseHandler also returns scrubbed Content with step state and never leaks secret.
	handler := ts.SkillUseHandler()
	out, hErr := handler(ctx, loop.ToolContext{
		AccountID: testAcctAcme,
		BotID:     testBotAtlas,
		RunID:     testRunID,
		Call: ports.ToolCall{
			ID:        "tc_fail_scrub",
			Name:      replay.SkillUseToolName,
			Arguments: json.RawMessage(fmt.Sprintf(`{"name":"wire-submit","mode":"fast","params":{"api_token":%q}}`, secretVal)),
		},
	})
	if hErr == nil || !out.IsError {
		t.Fatalf("expected IsError=true and non-nil error from SkillUseHandler, got out=%+v err=%v", out, hErr)
	}
	if !strings.Contains(out.Content, "step_1_submit") || !strings.Contains(out.Content, "MUST NOT be retried") {
		t.Fatalf("expected SkillUseHandler error Content to preserve dispatched no_retry step warning; got:\n%s", out.Content)
	}
	if strings.Contains(out.Content, secretVal) || strings.Contains(hErr.Error(), secretVal) {
		t.Fatalf("raw secret leaked from SkillUseHandler! content=%q err=%q", out.Content, hErr.Error())
	}
}

// --- Round 2 Incremental Bugbot Regression Tests (tool.go 1-2) ---

func TestToolRound2_1_MetadataOnlyTargetDegradesToGuidedWithoutBrowserRouter(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	crmSkill := loadCompiledCRMFixtureSkill(t)
	idx := loader.NewIndex()
	if err := idx.Add(crmSkill); err != nil {
		t.Fatalf("idx.Add: %v", err)
	}

	memAudit := actions.NewMemoryAuditRecorder()
	pol := replay.NewForceAskPolicy(polengine.New())
	appr := &recordingApprovals{answer: ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true}}
	// No BrowserRouter configured on actions.Service, and HasBrowserRouter is false.
	actSvc := actions.NewService(actions.Config{
		Policy:       pol,
		Approvals:    appr,
		Audit:        memAudit,
		TaintTracker: taint.New(),
	})

	guidedDrv := &countingDriver{
		inner: enginefake.New(enginefake.WithCatalog(&enginefake.Catalog{
			Models: []ports.ModelInfo{{ID: "fake-sonnet", ToolCalls: true}},
			Scripts: []enginefake.Script{{
				Name:  "guided-fallback-no-router",
				Steps: []enginefake.ScriptStep{{Text: "Guided testSkill succeeded cleanly."}},
			}},
		}), enginefake.WithScript("guided-fallback-no-router")),
	}
	guidedLoop, err := loop.NewRunner(loop.RunnerConfig{
		Events: noopEventSink{},
		DriverResolver: func(_ context.Context, roles registry.ModelRoles, role registry.RoleName) (ports.Driver, registry.ResolvedRole, error) {
			return guidedDrv, registry.ResolvedRole{Role: role, Ref: roles.Main}, nil
		},
		Tools:     loop.NewToolRegistry(),
		Policy:    pol,
		Approvals: appr,
		Audit:     loop.NewMemoryAuditRecorder(),
		MaxSteps:  3,
	})
	if err != nil {
		t.Fatalf("loop.NewRunner: %v", err)
	}

	runner, err := replay.NewRunner(replay.RunnerConfig{
		Actions:             actSvc,
		Policy:              pol,
		Approvals:           appr,
		Audit:               memAudit,
		Guided:              guidedLoop,
		ActionsUsesForceAsk: true,
		GuidedUsesForceAsk:  true,
		HasBrowserRouter:    false,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	hostOnline := true
	metadataOnlyTargets := []struct {
		name string
		tgt  actions.Target
	}{
		{name: "account_and_bot_only", tgt: actions.Target{AccountID: testAcctAcme, BotID: testBotAtlas}},
		{name: "browser_id_only", tgt: actions.Target{BrowserID: "browser_1"}},
		{name: "routing_mode_only", tgt: actions.Target{RoutingMode: ports.BrowserRoutingModeAuto}},
		{name: "placement_only", tgt: actions.Target{Placement: "cloud"}},
		{name: "current_url_only", tgt: actions.Target{CurrentURL: "https://hugo.localtest.me/fake/sites/crm"}},
		{name: "host_online_only", tgt: actions.Target{HostOnline: &hostOnline}},
		{name: "preferred_backend_only", tgt: actions.Target{PreferredBackend: ports.BrowserBackendPlaywrightMCP}},
	}

	for _, tc := range metadataOnlyTargets {
		t.Run(tc.name, func(t *testing.T) {
			ts, err := replay.NewToolset(replay.ToolConfig{
				Index:  idx,
				Runner: runner,
				ResolveTarget: func(_ context.Context, _ loop.ToolContext) (actions.Target, error) {
					return tc.tgt, nil
				},
			})
			if err != nil {
				t.Fatalf("NewToolset: %v", err)
			}

			// 1. SkillUseHandler in ModeAuto MUST degrade cleanly to ModeGuided (not attempt fast replay and fail).
			handler := ts.SkillUseHandler()
			out, hErr := handler(ctx, loop.ToolContext{
				AccountID: testAcctAcme,
				BotID:     testBotAtlas,
				RunID:     testRunID,
				Call:      ports.ToolCall{ID: "tc_auto_" + tc.name, Name: replay.SkillUseToolName, Arguments: json.RawMessage(`{"name":"crm-leads-export"}`)},
			})
			if hErr != nil {
				t.Fatalf("SkillUseHandler(auto) with metadata-only target should degrade to guided, got err: %v", hErr)
			}
			if out.Metadata["mode"] != string(replay.ModeGuided) {
				t.Fatalf("expected ModeGuided, got metadata=%+v", out.Metadata)
			}

			// 2. SkillUseHandler in ModeFast MUST fail with ErrNoBrowserTarget (never invoke Runner.Run).
			if _, fastErr := handler(ctx, loop.ToolContext{
				AccountID: testAcctAcme,
				BotID:     testBotAtlas,
				RunID:     testRunID,
				Call:      ports.ToolCall{ID: "tc_fast_" + tc.name, Name: replay.SkillUseToolName, Arguments: json.RawMessage(`{"name":"crm-leads-export","mode":"fast"}`)},
			}); !errors.Is(fastErr, actions.ErrNoBrowserTarget) {
				t.Fatalf("expected ErrNoBrowserTarget for ModeFast without router/session, got %v", fastErr)
			}

			// 3. Direct SkillUse in ModeAuto degrades to ModeGuided; ModeFast returns ErrNoBrowserTarget.
			tgtCopy := tc.tgt
			resAuto, err := ts.SkillUse(ctx, replay.SkillUseRequest{
				AccountID: testAcctAcme,
				BotID:     testBotAtlas,
				RunID:     testRunID,
				Name:      "crm-leads-export",
				Mode:      replay.ModeAuto,
				Target:    &tgtCopy,
			})
			if err != nil || resAuto.Mode != replay.ModeGuided {
				t.Fatalf("SkillUse(auto) expected ModeGuided, got res=%+v err=%v", resAuto, err)
			}
			if _, err := ts.SkillUse(ctx, replay.SkillUseRequest{
				AccountID: testAcctAcme,
				BotID:     testBotAtlas,
				RunID:     testRunID,
				Name:      "crm-leads-export",
				Mode:      replay.ModeFast,
				Target:    &tgtCopy,
			}); !errors.Is(err, actions.ErrNoBrowserTarget) {
				t.Fatalf("SkillUse(fast) expected ErrNoBrowserTarget, got %v", err)
			}
		})
	}

	// 4. TestSkill in ModeAuto with metadata-only target without router degrades cleanly to ModeGuided.
	ts, err := replay.NewToolset(replay.ToolConfig{Index: idx, Runner: runner})
	if err != nil {
		t.Fatalf("NewToolset: %v", err)
	}
	resTest, err := ts.TestSkill(ctx, replay.TestSkillRequest{
		AccountID:      testAcctAcme,
		BotID:          testBotAtlas,
		ConversationID: testConvID,
		RunID:          testRunID,
		Skill:          crmSkill,
		Mode:           replay.ModeAuto,
		Target:         actions.Target{AccountID: testAcctAcme, BotID: testBotAtlas, BrowserID: "browser_1"},
		GuidedTemplate: defaultGuidedTemplate(),
	})
	if err != nil {
		t.Fatalf("TestSkill(auto) with metadata-only target failed: %v", err)
	}
	if !resTest.Completed || resTest.Mode != replay.ModeGuided || !resTest.ForceAsk {
		t.Fatalf("expected TestSkill to degrade cleanly to ModeGuided, got %+v", resTest)
	}
}

func TestToolRound2_2_ResolveGuidedErrorDoesNotBreakGuidedSkillUseCalls(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	crmSkill := loadCompiledCRMFixtureSkill(t)
	guidedOnlySkill, err := loader.LoadFiles("weekly-summary", []loader.InputFile{
		{Path: "SKILL.md", Content: []byte("---\nname: weekly-summary\ndescription: Summarize weekly notes.\n---\n\n## Steps\nSummarize weekly notes.\n")},
	}, loader.WithSource(loader.SourceAuthored), loader.WithScope(loader.ScopeBot), loader.WithRevision(1))
	if err != nil {
		t.Fatalf("LoadFiles: %v", err)
	}

	idx := loader.NewIndex()
	if err := idx.Add(crmSkill); err != nil {
		t.Fatalf("idx.Add crm: %v", err)
	}
	if err := idx.Add(guidedOnlySkill); err != nil {
		t.Fatalf("idx.Add guided: %v", err)
	}

	sess := newFakeCRMSession("Download CSV")
	snapSvc := snapshot.NewService(snapshot.Config{})
	memAudit := actions.NewMemoryAuditRecorder()
	pol := replay.NewForceAskPolicy(polengine.New())
	appr := &recordingApprovals{answer: ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true}}
	actSvc := actions.NewService(actions.Config{
		Snapshots:    snapSvc,
		Policy:       pol,
		Approvals:    appr,
		Audit:        memAudit,
		TaintTracker: taint.New(),
	})

	sentinelErr := errors.New("run metadata store unavailable")
	var resolveGuidedCalls int

	runner, err := replay.NewRunner(replay.RunnerConfig{
		Actions:   actSvc,
		Policy:    pol,
		Approvals: appr,
		Audit:     memAudit,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	tsWithBrowser, err := replay.NewToolset(replay.ToolConfig{
		Index:  idx,
		Runner: runner,
		ResolveTarget: func(_ context.Context, tc loop.ToolContext) (actions.Target, error) {
			return actions.Target{AccountID: tc.AccountID, BotID: tc.BotID, RunID: tc.RunID, Mode: ports.PolicyModeFull, BrowserSession: sess}, nil
		},
		ResolveGuided: func(_ context.Context, _ loop.ToolContext) (*loop.Run, error) {
			resolveGuidedCalls++
			return nil, sentinelErr
		},
	})
	if err != nil {
		t.Fatalf("NewToolset(withBrowser): %v", err)
	}
	handlerWithBrowser := tsWithBrowser.SkillUseHandler()

	// 1. SKILL.md-only skill in ModeAuto MUST succeed without calling resolveGuided.
	outGuidedOnly, err := handlerWithBrowser(ctx, loop.ToolContext{
		AccountID: testAcctAcme,
		BotID:     testBotAtlas,
		RunID:     testRunID,
		Call:      ports.ToolCall{ID: "tc_g1", Name: replay.SkillUseToolName, Arguments: json.RawMessage(`{"name":"weekly-summary"}`)},
	})
	if err != nil || outGuidedOnly.Metadata["mode"] != string(replay.ModeGuided) {
		t.Fatalf("SKILL.md-only skill must succeed even when resolveGuided would fail; got out=%+v err=%v", outGuidedOnly, err)
	}

	// 2. Explicit mode="guided" on replay skill MUST succeed without calling resolveGuided.
	outExplicitGuided, err := handlerWithBrowser(ctx, loop.ToolContext{
		AccountID: testAcctAcme,
		BotID:     testBotAtlas,
		RunID:     testRunID,
		Call:      ports.ToolCall{ID: "tc_g2", Name: replay.SkillUseToolName, Arguments: json.RawMessage(`{"name":"crm-leads-export","mode":"guided"}`)},
	})
	if err != nil || outExplicitGuided.Metadata["mode"] != string(replay.ModeGuided) {
		t.Fatalf("explicit mode=guided must succeed even when resolveGuided would fail; got out=%+v err=%v", outExplicitGuided, err)
	}

	// 3. ModeAuto on replay skill WITHOUT a browser target MUST succeed in ModeGuided without calling resolveGuided.
	tsNoBrowser, err := replay.NewToolset(replay.ToolConfig{
		Index:  idx,
		Runner: runner,
		ResolveGuided: func(_ context.Context, _ loop.ToolContext) (*loop.Run, error) {
			resolveGuidedCalls++
			return nil, sentinelErr
		},
	})
	if err != nil {
		t.Fatalf("NewToolset(noBrowser): %v", err)
	}
	outNoBrowser, err := tsNoBrowser.SkillUseHandler()(ctx, loop.ToolContext{
		AccountID: testAcctAcme,
		BotID:     testBotAtlas,
		RunID:     testRunID,
		Call:      ports.ToolCall{ID: "tc_g3", Name: replay.SkillUseToolName, Arguments: json.RawMessage(`{"name":"crm-leads-export"}`)},
	})
	if err != nil || outNoBrowser.Metadata["mode"] != string(replay.ModeGuided) {
		t.Fatalf("ModeAuto without browser must succeed in ModeGuided even when resolveGuided would fail; got out=%+v err=%v", outNoBrowser, err)
	}

	if resolveGuidedCalls != 0 {
		t.Fatalf("resolveGuided must NOT be called for guided-mode paths, got %d calls", resolveGuidedCalls)
	}

	// 4. Re-entrant skill_use inside guided fallback (withGuidedSkillContext) MUST succeed without calling resolveGuided.
	reentrantDrv := &countingDriver{
		inner: enginefake.New(enginefake.WithCatalog(&enginefake.Catalog{
			Models: []ports.ModelInfo{{ID: "fake-sonnet", ToolCalls: true}},
			Scripts: []enginefake.Script{{
				Name: "reentrant-with-failing-resolve-guided",
				Steps: []enginefake.ScriptStep{
					{
						ToolCalls: []enginefake.ScriptToolCall{
							{ID: "tc_re1", Name: replay.SkillUseToolName, Arguments: json.RawMessage(`{"name":"crm-leads-export"}`)},
							{ID: "tc_re2", Name: replay.SkillUseToolName, Arguments: json.RawMessage(`{"name":"crm-leads-export","mode":"fast"}`)},
						},
					},
					{
						ToolCalls: []enginefake.ScriptToolCall{
							{ID: "tc_click_ok", Name: "browser_click", Arguments: json.RawMessage(`{"ref":"e4","button_label":"Download CSV"}`)},
						},
					},
					{Text: "Done after re-entrant skill_use."},
				},
			}},
		}), enginefake.WithScript("reentrant-with-failing-resolve-guided")),
	}
	reg := loop.NewToolRegistry()
	if err := snapSvc.RegisterTools(reg, func(_ context.Context, _ loop.ToolContext) (snapshot.ToolTarget, error) {
		return snapshot.ToolTarget{Backend: sess}, nil
	}); err != nil {
		t.Fatalf("snapshot RegisterTools: %v", err)
	}
	if err := actSvc.RegisterTools(reg, func(_ context.Context, tc loop.ToolContext) (actions.Target, error) {
		return actions.Target{AccountID: tc.AccountID, BotID: tc.BotID, ConversationID: tc.ConversationID, RunID: tc.RunID, Origin: tc.Origin, Mode: ports.PolicyModeFull, BrowserSession: sess}, nil
	}); err != nil {
		t.Fatalf("actions RegisterTools: %v", err)
	}
	if err := tsWithBrowser.RegisterSkillUseTool(reg); err != nil {
		t.Fatalf("RegisterSkillUseTool: %v", err)
	}
	guidedLoop, err := loop.NewRunner(loop.RunnerConfig{
		Events: noopEventSink{},
		DriverResolver: func(_ context.Context, roles registry.ModelRoles, role registry.RoleName) (ports.Driver, registry.ResolvedRole, error) {
			return reentrantDrv, registry.ResolvedRole{Role: role, Ref: roles.Main}, nil
		},
		Tools:     reg,
		Policy:    pol,
		Approvals: appr,
		Audit:     loop.NewMemoryAuditRecorder(),
		MaxSteps:  6,
	})
	if err != nil {
		t.Fatalf("loop.NewRunner: %v", err)
	}
	fbRunner, err := replay.NewRunner(replay.RunnerConfig{
		Actions:             actSvc,
		Policy:              pol,
		Approvals:           appr,
		Audit:               memAudit,
		Guided:              guidedLoop,
		ActionsUsesForceAsk: true,
		GuidedUsesForceAsk:  true,
	})
	if err != nil {
		t.Fatalf("NewRunner(fb): %v", err)
	}
	fbRes, fbErr := fbRunner.Run(ctx, replay.RunRequest{
		AccountID:      testAcctAcme,
		BotID:          testBotAtlas,
		ConversationID: testConvID,
		RunID:          testRunID,
		Skill:          crmSkill,
		Target:         actions.Target{Mode: ports.PolicyModeFull, BrowserSession: sess},
		GuidedTemplate: defaultGuidedTemplate(),
	})
	if fbErr != nil || !fbRes.Completed || !fbRes.FellBack {
		t.Fatalf("re-entrant skill_use inside guided fallback must succeed when resolveGuided fails; got res=%+v err=%v", fbRes, fbErr)
	}
	if resolveGuidedCalls != 0 {
		t.Fatalf("resolveGuided must NOT be called during re-entrant guided skill_use, got %d calls", resolveGuidedCalls)
	}

	// 5. ModeFast on replay skill with live browser MUST still invoke resolveGuided and fail closed!
	clicksBefore := sess.ClickCount("nat_leads")
	outFast, fastErr := handlerWithBrowser(ctx, loop.ToolContext{
		AccountID: testAcctAcme,
		BotID:     testBotAtlas,
		RunID:     testRunID,
		Call:      ports.ToolCall{ID: "tc_fast_fail", Name: replay.SkillUseToolName, Arguments: json.RawMessage(`{"name":"crm-leads-export","mode":"fast"}`)},
	})
	if !errors.Is(fastErr, sentinelErr) || !outFast.IsError {
		t.Fatalf("expected ModeFast to fail closed on resolveGuided error, got out=%+v err=%v", outFast, fastErr)
	}
	if resolveGuidedCalls != 1 {
		t.Fatalf("expected resolveGuided called once for ModeFast, got %d", resolveGuidedCalls)
	}
	if sess.ClickCount("nat_leads") != clicksBefore {
		t.Fatalf("ModeFast must fail closed BEFORE dispatching any browser clicks")
	}
}

// --- Round 3 Incremental Bugbot Regression Test (tool.go router target backfill) ---

type recordingPolicySpy struct {
	inner ports.Policy
	mu    sync.Mutex
	reqs  []ports.PolicyRequest
}

func (p *recordingPolicySpy) Decide(ctx context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
	p.mu.Lock()
	p.reqs = append(p.reqs, req)
	p.mu.Unlock()
	return p.inner.Decide(ctx, req)
}

func (p *recordingPolicySpy) Requests() []ports.PolicyRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]ports.PolicyRequest, len(p.reqs))
	copy(out, p.reqs)
	return out
}

func TestToolRound3_RouterTargetBackfillPreservesModeAndTainted(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	crmSkill := loadCompiledCRMFixtureSkill(t)
	idx := loader.NewIndex()
	if err := idx.Add(crmSkill); err != nil {
		t.Fatalf("idx.Add: %v", err)
	}

	sess := newFakeCRMSession("Export")
	router := &stubReplayRouter{
		decision: ports.RouteDecision{
			BackendKind: ports.BrowserBackendPlaywrightMCP,
			Tier:        ports.BrowserTierStateless,
			Mode:        ports.BrowserRoutingModeAuto,
		},
	}
	backend := &stubReplayBackend{kind: ports.BrowserBackendPlaywrightMCP, sess: sess}

	memAudit := actions.NewMemoryAuditRecorder()
	polSpy := &recordingPolicySpy{inner: replay.NewForceAskPolicy(polengine.New())}
	appr := &recordingApprovals{answer: ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true}}
	actSvc := actions.NewService(actions.Config{
		Router:       router,
		Backends:     map[ports.BrowserBackendKind]ports.BrowserBackend{ports.BrowserBackendPlaywrightMCP: backend},
		Policy:       polSpy,
		Approvals:    appr,
		Audit:        memAudit,
		TaintTracker: taint.New(),
	})
	runner, err := replay.NewRunner(replay.RunnerConfig{
		Actions:             actSvc,
		Policy:              polSpy,
		Approvals:           appr,
		Audit:               memAudit,
		ActionsUsesForceAsk: true,
		HasBrowserRouter:    true,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	// 1. Router-backed TestSkill with zero-value Target + request/ctx AccountID/BotID
	// must resolve as fast replay (both ModeAuto and ModeFast) instead of ErrNoBrowserTarget / ModeGuided.
	tsBase, err := replay.NewToolset(replay.ToolConfig{Index: idx, Runner: runner})
	if err != nil {
		t.Fatalf("NewToolset(base): %v", err)
	}
	for _, mode := range []replay.Mode{replay.ModeAuto, replay.ModeFast} {
		resTest, err := tsBase.TestSkill(ctx, replay.TestSkillRequest{
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			ConversationID: testConvID,
			RunID:          testRunID,
			Skill:          crmSkill,
			Mode:           mode,
			// Zero-value Target: relies on ctx/request AccountID & BotID with HasBrowserRouter=true.
			Target: actions.Target{},
		})
		if err != nil {
			t.Fatalf("TestSkill(%s, zero-value Target, HasBrowserRouter=true) failed: %v", mode, err)
		}
		if !resTest.Completed || resTest.Mode != replay.ModeFast || !resTest.ForceAsk {
			t.Fatalf("TestSkill(%s) expected completed fast ForceAsk replay, got %+v", mode, resTest)
		}
	}

	// 2. Router-backed SkillUse with partial non-nil Target (no AccountID/BotID on Target,
	// relying on top-level req.BotID + ctx account) must run fast replay in ModeAuto and ModeFast
	// while preserving Mode/Tainted from the partial Target.
	for _, mode := range []replay.Mode{replay.ModeAuto, replay.ModeFast} {
		resUse, err := tsBase.SkillUse(ctx, replay.SkillUseRequest{
			BotID:          testBotAtlas,
			ConversationID: testConvID,
			RunID:          testRunID,
			Name:           "crm-leads-export",
			Mode:           mode,
			Target:         &actions.Target{Mode: ports.PolicyModeFull, Tainted: true},
		})
		if err != nil {
			t.Fatalf("SkillUse(%s, partial Target, HasBrowserRouter=true) failed: %v", mode, err)
		}
		if resUse.Mode != replay.ModeFast || resUse.Replay == nil || !resUse.Replay.Completed {
			t.Fatalf("SkillUse(%s) expected completed fast replay, got %+v", mode, resUse)
		}
	}

	// 3. SkillUseHandler where ResolveTarget returns Mode + Tainted while relying on
	// loop.ToolContext / ctx for AccountID and BotID MUST NOT drop targetPtr to nil or
	// lose Mode / Tainted when invoking fast replay.
	reqsBefore := len(polSpy.Requests())
	tsHandler, err := replay.NewToolset(replay.ToolConfig{
		Index:  idx,
		Runner: runner,
		ResolveTarget: func(_ context.Context, _ loop.ToolContext) (actions.Target, error) {
			return actions.Target{
				Mode:    ports.PolicyModeAsk,
				Tainted: true,
			}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewToolset(handler): %v", err)
	}
	out, err := tsHandler.SkillUseHandler()(context.Background(), loop.ToolContext{
		AccountID:      testAcctAcme,
		BotID:          testBotAtlas,
		ConversationID: testConvID,
		RunID:          testRunID,
		Origin:         "user",
		Call: ports.ToolCall{
			ID:        "tc_r3_preserve",
			Name:      replay.SkillUseToolName,
			Arguments: json.RawMessage(`{"name":"crm-leads-export"}`),
		},
	})
	if err != nil {
		t.Fatalf("SkillUseHandler(router-backed Mode+Tainted) failed: %v", err)
	}
	if out.Metadata["mode"] != string(replay.ModeFast) {
		t.Fatalf("expected ModeFast, got metadata=%+v", out.Metadata)
	}
	newReqs := polSpy.Requests()[reqsBefore:]
	if len(newReqs) == 0 {
		t.Fatal("expected policy.Decide requests during fast replay")
	}
	sawModeAsk := false
	sawTainted := false
	for _, pr := range newReqs {
		if pr.Mode == ports.PolicyModeAsk {
			sawModeAsk = true
		}
		if pr.Tainted {
			sawTainted = true
		}
	}
	if !sawModeAsk || !sawTainted {
		t.Fatalf("ResolveTarget Mode=ask and Tainted=true were lost! sawModeAsk=%v sawTainted=%v reqs=%+v", sawModeAsk, sawTainted, newReqs)
	}

	// 4. When ResolveTarget explicitly returns an error on a router-backed Runner in ModeAuto,
	// SkillUseHandler degrades cleanly to ModeGuided instead of overriding the error.
	tsErrTarget, err := replay.NewToolset(replay.ToolConfig{
		Index:  idx,
		Runner: runner,
		ResolveTarget: func(_ context.Context, _ loop.ToolContext) (actions.Target, error) {
			return actions.Target{}, actions.ErrNoBrowserTarget
		},
	})
	if err != nil {
		t.Fatalf("NewToolset(errTarget): %v", err)
	}
	outDegraded, err := tsErrTarget.SkillUseHandler()(ctx, loop.ToolContext{
		AccountID: testAcctAcme,
		BotID:     testBotAtlas,
		RunID:     testRunID,
		Call: ports.ToolCall{
			ID:        "tc_r3_err_degrade",
			Name:      replay.SkillUseToolName,
			Arguments: json.RawMessage(`{"name":"crm-leads-export"}`),
		},
	})
	if err != nil || outDegraded.Metadata["mode"] != string(replay.ModeGuided) {
		t.Fatalf("expected ModeAuto with ResolveTarget error to degrade to ModeGuided; got out=%+v err=%v", outDegraded, err)
	}
}

func TestToolRound4_CanonicalModeEnforcesResolveTargetErrors(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	crmSkill := loadCompiledCRMFixtureSkill(t)
	idx := loader.NewIndex()
	if err := idx.Add(crmSkill); err != nil {
		t.Fatalf("idx.Add: %v", err)
	}

	sess := newFakeCRMSession("Export")
	router := &stubReplayRouter{
		decision: ports.RouteDecision{
			BackendKind: ports.BrowserBackendPlaywrightMCP,
			Tier:        ports.BrowserTierStateless,
			Mode:        ports.BrowserRoutingModeAuto,
		},
	}
	backend := &stubReplayBackend{kind: ports.BrowserBackendPlaywrightMCP, sess: sess}
	memAudit := actions.NewMemoryAuditRecorder()
	pol := replay.NewForceAskPolicy(polengine.New())
	appr := &recordingApprovals{answer: ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true}}
	actSvc := actions.NewService(actions.Config{
		Router:       router,
		Backends:     map[ports.BrowserBackendKind]ports.BrowserBackend{ports.BrowserBackendPlaywrightMCP: backend},
		Policy:       pol,
		Approvals:    appr,
		Audit:        memAudit,
		TaintTracker: taint.New(),
	})
	runner, err := replay.NewRunner(replay.RunnerConfig{
		Actions:             actSvc,
		Policy:              pol,
		Approvals:           appr,
		Audit:               memAudit,
		ActionsUsesForceAsk: true,
		HasBrowserRouter:    true,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	targetErr := errors.New("paired computer offline")
	ts, err := replay.NewToolset(replay.ToolConfig{
		Index:  idx,
		Runner: runner,
		ResolveTarget: func(_ context.Context, _ loop.ToolContext) (actions.Target, error) {
			return actions.Target{}, targetErr
		},
	})
	if err != nil {
		t.Fatalf("NewToolset: %v", err)
	}
	handler := ts.SkillUseHandler()

	// 1. Non-canonical " FAST " must fail closed with targetErr (never synthesize a router target).
	outFast, errFast := handler(ctx, loop.ToolContext{
		AccountID: testAcctAcme,
		BotID:     testBotAtlas,
		RunID:     testRunID,
		Call:      ports.ToolCall{ID: "tc_r4_fast", Name: replay.SkillUseToolName, Arguments: json.RawMessage(`{"name":"crm-leads-export","mode":" FAST "}`)},
	})
	if !errors.Is(errFast, targetErr) || !outFast.IsError {
		t.Fatalf("expected non-canonical ' FAST ' to fail closed with targetErr, got out=%+v err=%v", outFast, errFast)
	}

	// 2. Non-canonical " AUTO " and whitespace-only "   " must degrade cleanly to ModeGuided.
	for _, rawMode := range []string{" AUTO ", "   "} {
		outAuto, errAuto := handler(ctx, loop.ToolContext{
			AccountID: testAcctAcme,
			BotID:     testBotAtlas,
			RunID:     testRunID,
			Call:      ports.ToolCall{ID: "tc_r4_auto", Name: replay.SkillUseToolName, Arguments: json.RawMessage(fmt.Sprintf(`{"name":"crm-leads-export","mode":%q}`, rawMode))},
		})
		if errAuto != nil || outAuto.Metadata["mode"] != string(replay.ModeGuided) {
			t.Fatalf("mode=%q: expected degrade to ModeGuided, got out=%+v err=%v", rawMode, outAuto, errAuto)
		}
	}

	// 3. Non-canonical " GUIDED " must succeed in ModeGuided without invoking router.
	outGuided, errGuided := handler(ctx, loop.ToolContext{
		AccountID: testAcctAcme,
		BotID:     testBotAtlas,
		RunID:     testRunID,
		Call:      ports.ToolCall{ID: "tc_r4_guided", Name: replay.SkillUseToolName, Arguments: json.RawMessage(`{"name":"crm-leads-export","mode":" GUIDED "}`)},
	})
	if errGuided != nil || outGuided.Metadata["mode"] != string(replay.ModeGuided) {
		t.Fatalf("expected ' GUIDED ' to succeed in ModeGuided, got out=%+v err=%v", outGuided, errGuided)
	}

	// 4. Unknown mode string must fail closed with ErrInvalidInput.
	outInvalid, errInvalid := handler(ctx, loop.ToolContext{
		AccountID: testAcctAcme,
		BotID:     testBotAtlas,
		RunID:     testRunID,
		Call:      ports.ToolCall{ID: "tc_r4_invalid", Name: replay.SkillUseToolName, Arguments: json.RawMessage(`{"name":"crm-leads-export","mode":"turbo"}`)},
	})
	if !errors.Is(errInvalid, ports.ErrInvalidInput) || !outInvalid.IsError {
		t.Fatalf("expected unknown mode to fail with ErrInvalidInput, got out=%+v err=%v", outInvalid, errInvalid)
	}

	if router.Calls() != 0 || sess.ClickCount("nat_leads") != 0 {
		t.Fatalf("expected 0 router calls and 0 browser clicks when ResolveTarget fails, got router=%d clicks=%d", router.Calls(), sess.ClickCount("nat_leads"))
	}
}

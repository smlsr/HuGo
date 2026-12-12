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

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/browser/actions"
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
			Actions:   actSvc,
			Policy:    pol,
			Approvals: appr,
			Audit:     memAudit,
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
			Actions:   actSvc,
			Policy:    pol,
			Approvals: appr,
			Audit:     memAudit,
			Guided:    guided,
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
			Actions:   actSvc,
			Policy:    pol,
			Approvals: appr,
			Audit:     memAudit,
			Guided:    guided,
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

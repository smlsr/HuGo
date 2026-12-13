// Deliverable 3 for Ticket: VER-E2E-CORE.
// E2E-03 Teach & replay: record the canonical CRM fixture demo, compile to
// replay.yaml + 7-section SKILL.md, save to the skill store, run by name in
// fast replay with 0 model calls and pre-dispatch audit rows, then rename the
// Export button and observe guided fallback completion via the fake engine.
package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/browser/actions"
	"github.com/hugo-ai/hugo/internal/browser/snapshot"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	polengine "github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/skills/loader"
	skillsstore "github.com/hugo-ai/hugo/internal/skills/store"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/teach/compile"
	"github.com/hugo-ai/hugo/internal/teach/recorder"
	"github.com/hugo-ai/hugo/internal/teach/replay"
	"github.com/hugo-ai/hugo/internal/teach/session"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	enginefake "github.com/hugo-ai/hugo/pkg/ports/engine/fake"
)

// Valid 1x1 PNG used for offline key-frame blob storage during Teach compilation.
var teachTinyPNG = []byte{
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

type teachCountingDriver struct {
	inner       ports.Driver
	streamCalls atomic.Int32
}

func (d *teachCountingDriver) Kind() ports.Kind                 { return d.inner.Kind() }
func (d *teachCountingDriver) Describe() ports.EngineDescriptor { return d.inner.Describe() }
func (d *teachCountingDriver) Models(ctx context.Context) ([]ports.ModelInfo, error) {
	return d.inner.Models(ctx)
}
func (d *teachCountingDriver) Stream(ctx context.Context, req ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
	d.streamCalls.Add(1)
	return d.inner.Stream(ctx, req, out)
}

type teachRecordingHandle struct {
	sessionID string
	result    recorder.RecordingResult
}

func (h *teachRecordingHandle) SessionID() string { return h.sessionID }
func (h *teachRecordingHandle) Stop(_ context.Context) (recorder.RecordingResult, error) {
	return h.result, nil
}

type teachEventSink struct {
	mu    sync.Mutex
	types []string
}

func (s *teachEventSink) Append(_ context.Context, req eventlog.AppendRequest) (gen.EventEnvelope, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if req.Event != nil {
		s.types = append(s.types, req.Event.Type())
	}
	return gen.EventEnvelope{}, nil
}

type teachCardSink struct {
	mu    sync.Mutex
	cards []session.DraftCardEvent
}

func (s *teachCardSink) EmitDraftCard(_ context.Context, ev session.DraftCardEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cards = append(s.cards, ev)
	return nil
}

type teachLoopEventSink struct{}

func (teachLoopEventSink) Append(_ context.Context, _ eventlog.AppendRequest) (gen.EventEnvelope, error) {
	return gen.EventEnvelope{}, nil
}

type teachAutoApprovals struct {
	mu       sync.Mutex
	requests []ports.ApprovalRequest
}

func (a *teachAutoApprovals) Await(_ context.Context, req ports.ApprovalRequest) (ports.ApprovalAnswer, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.requests = append(a.requests, req)
	return ports.ApprovalAnswer{
		ApprovalID: fmt.Sprintf("apr_teach_%d", len(a.requests)),
		Kind:       ports.ApprovalAllowOnce,
		Allowed:    true,
	}, nil
}

func (a *teachAutoApprovals) Answer(_ context.Context, _ string, _ ports.ApprovalAnswer) error {
	return nil
}

// teachCRMSession is a deterministic stateful CRM browser session supporting
// both the original "Export" button (fast replay) and renamed "Download CSV"
// button (guided fallback).
type teachCRMSession struct {
	mu            sync.Mutex
	currentURL    string
	exportBtnName string
	clicks        map[string]int
	typed         map[string]string
}

func newTeachCRMSession(exportBtnName string) *teachCRMSession {
	return &teachCRMSession{
		exportBtnName: exportBtnName,
		clicks:        make(map[string]int),
		typed:         make(map[string]string),
	}
}

func (s *teachCRMSession) ID() string { return "teach-crm-sess-1" }
func (s *teachCRMSession) BackendKind() ports.BrowserBackendKind {
	return ports.BrowserBackendBoxChromeDP
}
func (s *teachCRMSession) RemoteSessionID() string                               { return "" }
func (s *teachCRMSession) RemoteContextID() string                               { return "" }
func (s *teachCRMSession) Close() error                                          { return nil }
func (s *teachCRMSession) Select(_ context.Context, _ string, _ []string) error  { return nil }
func (s *teachCRMSession) Press(_ context.Context, _ string) error               { return nil }
func (s *teachCRMSession) Wait(_ context.Context, _ ports.BrowserWaitOpts) error { return nil }
func (s *teachCRMSession) Extract(_ context.Context, _ ports.BrowserExtractRequest) (ports.BrowserExtractResult, error) {
	return ports.BrowserExtractResult{Tainted: true}, nil
}
func (s *teachCRMSession) Tabs(_ context.Context) ([]ports.BrowserTab, error) {
	return []ports.BrowserTab{{ID: "tab-1", URL: s.currentURL, Active: true}}, nil
}
func (s *teachCRMSession) Upload(_ context.Context, _ ports.BrowserUploadRequest) error { return nil }
func (s *teachCRMSession) Download(_ context.Context, _ ports.BrowserDownloadRequest) (ports.BrowserDownloadResult, error) {
	return ports.BrowserDownloadResult{}, nil
}
func (s *teachCRMSession) LiveView(_ context.Context) (ports.LiveViewHandoff, error) {
	return ports.LiveViewHandoff{}, nil
}
func (s *teachCRMSession) Screenshot(_ context.Context, _ ports.BrowserScreenshotOpts) (ports.BrowserScreenshot, error) {
	return ports.BrowserScreenshot{MIMEType: "image/png", Data: teachTinyPNG, Tainted: true}, nil
}

func (s *teachCRMSession) Navigate(_ context.Context, rawURL string, _ ports.BrowserNavigateOpts) (ports.BrowserPageInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.currentURL = rawURL
	return ports.BrowserPageInfo{URL: rawURL, Title: "Acme CRM"}, nil
}

func (s *teachCRMSession) Snapshot(_ context.Context, _ ports.BrowserSnapshotOpts) (ports.BrowserSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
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

func (s *teachCRMSession) Click(_ context.Context, ref string, _ ports.BrowserClickOpts) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clicks[ref]++
	if ref == "nat_leads" {
		s.currentURL = "https://hugo.localtest.me/fake/sites/crm/leads"
	}
	return nil
}

func (s *teachCRMSession) Type(_ context.Context, ref string, text string, _ ports.BrowserTypeOpts) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.typed[ref] = text
	return nil
}

func fixtureCRMTeachEvents(base time.Time, frameRef string) []recorder.Event {
	crmURL := "https://hugo.localtest.me/fake/sites/crm"
	leadsURL := "https://hugo.localtest.me/fake/sites/crm/leads"
	return []recorder.Event{
		{At: base, Kind: recorder.KindNavigate, URL: crmURL},
		// Raw noise: blank click + scroll burst that Pass 1 collapses.
		{At: base.Add(time.Second), Kind: recorder.KindClick, URL: crmURL, Target: &recorder.Target{Role: "body", CSS: "body"}},
		{At: base.Add(2 * time.Second), Kind: recorder.KindScroll, URL: crmURL, X: 0, Y: 180},
		// Step 1: Click Leads link + bounce click.
		{
			At:   base.Add(3 * time.Second),
			Kind: recorder.KindClick,
			URL:  crmURL,
			Target: &recorder.Target{
				Role:   "link",
				Name:   "Leads",
				TestID: "nav-leads",
				CSS:    "#nav-leads",
			},
			Frame: frameRef,
		},
		{
			At:     base.Add(3*time.Second + 75*time.Millisecond),
			Kind:   recorder.KindClick,
			URL:    crmURL,
			Target: &recorder.Target{Role: "link", Name: "Leads", TestID: "nav-leads", CSS: "#nav-leads"},
		},
		{At: base.Add(4 * time.Second), Kind: recorder.KindNavigate, URL: leadsURL},
		{At: base.Add(5 * time.Second), Kind: recorder.KindNote, URL: leadsURL, Note: "Filter leads by date range before exporting."},
		// Step 2: Incremental typing into Date range textbox.
		{
			At:     base.Add(6 * time.Second),
			Kind:   recorder.KindInput,
			URL:    leadsURL,
			Value:  "2026-01",
			Target: &recorder.Target{Role: "textbox", Name: "Date range", Label: "Date range", TestID: "crm-date-range", CSS: "#date-range"},
		},
		{
			At:     base.Add(7 * time.Second),
			Kind:   recorder.KindInput,
			URL:    leadsURL,
			Value:  "2026-01-01 to 2026-01-31",
			Target: &recorder.Target{Role: "textbox", Name: "Date range", Label: "Date range", TestID: "crm-date-range", CSS: "#date-range"},
		},
		// Step 3: Click Export button.
		{
			At:   base.Add(8 * time.Second),
			Kind: recorder.KindClick,
			URL:  leadsURL,
			Target: &recorder.Target{
				Role:   "button",
				Name:   "Export",
				TestID: "crm-export-btn",
				CSS:    "#export-btn",
			},
			Frame: frameRef,
		},
		{At: base.Add(9 * time.Second), Kind: recorder.KindDownload, URL: leadsURL, Value: "leads-2026-01.csv"},
	}
}

func buildTeachGuidedRunner(
	t *testing.T,
	drv ports.Driver,
	snapSvc *snapshot.Service,
	actSvc *actions.Service,
	sess ports.BrowserSession,
	pol ports.Policy,
	appr ports.Approvals,
) *loop.Runner {
	t.Helper()
	reg := loop.NewToolRegistry()
	if err := snapSvc.RegisterTools(reg, func(_ context.Context, _ loop.ToolContext) (snapshot.ToolTarget, error) {
		return snapshot.ToolTarget{Backend: sess}, nil
	}); err != nil {
		t.Fatalf("snapshot.RegisterTools: %v", err)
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
		t.Fatalf("actions.RegisterTools: %v", err)
	}
	r, err := loop.NewRunner(loop.RunnerConfig{
		Events: teachLoopEventSink{},
		DriverResolver: func(_ context.Context, roles registry.ModelRoles, role registry.RoleName) (ports.Driver, registry.ResolvedRole, error) {
			return drv, registry.ResolvedRole{Role: role, Ref: roles.Main}, nil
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
	return r
}

func runTeachScenario(t *testing.T) ScenarioEvidence {
	t.Helper()
	ctx := context.Background()
	acctCtx := ports.WithAccount(ctx, acmeAccountID)
	baseTime := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	clk := corefakes.NewFakeClock(baseTime)
	logger := newE2ELogger(io.Discard)

	blobs := corefakes.NewMemoryBlobs(clk)
	frameBlob, err := blobs.Put(acctCtx, bytes.NewReader(teachTinyPNG), "image/png")
	if err != nil {
		t.Fatalf("blobs.Put keyframe: %v", err)
	}
	frameRef := "blob:" + frameBlob.SHA256

	// Build real two-pass Teach compiler backed by scripted fake upkeep model (zero live vendors).
	pbJSON, _ := json.Marshal(compile.Playbook{
		Name:        "export-crm-leads",
		Title:       "Export CRM Leads",
		Description: "Export Acme CRM leads filtered by a date range.",
		WhenToUse:   "Use when asked to export CRM leads for a date range.",
		Inputs: []compile.DraftInput{{
			Name:        "date range",
			Required:    true,
			Description: "Date range used to filter leads before exporting.",
			Example:     "2026-01-01 to 2026-01-31",
		}},
		Steps: []string{
			"Open https://hugo.localtest.me/fake/sites/crm.",
			"Click the Leads link.",
			"Type the date range into Date range.",
			"Click the Export (or Download CSV) button.",
		},
		HowToCheck:         "Confirm the leads page loaded and CSV export completed.",
		WhatToReturn:       "Return confirmation of the exported CSV leads.",
		ApprovalBoundaries: compile.DefaultApprovalBoundaries,
		FailureHandling:    compile.DefaultFailureHandling,
	})
	upkeepDriver := enginefake.New(
		enginefake.WithCatalog(&enginefake.Catalog{
			Models: []ports.ModelInfo{{ID: "fake-upkeep", DisplayName: "Fake Upkeep"}},
			Scripts: []enginefake.Script{{
				Name: "compile-crm",
				Steps: []enginefake.ScriptStep{{
					Text:       string(pbJSON),
					StopReason: ports.StopReasonEndTurn,
					Usage:      &ports.TokenUsage{InputTokens: 40, OutputTokens: 30, TotalTokens: 70},
				}},
			}},
		}),
		enginefake.WithScript("compile-crm"),
	)
	compiler, err := compile.NewCompiler(compile.CompilerConfig{
		Driver: upkeepDriver,
		Model:  "fake-upkeep",
		Blobs:  blobs,
		Clock:  clk,
		Logger: logger,
	})
	if err != nil {
		t.Fatalf("compile.NewCompiler: %v", err)
	}

	// Build real skill store + loader index + Teach session manager.
	teachRepo := corefakes.NewMemoryRepo[mcpskills.TeachRecording](func(r mcpskills.TeachRecording) string { return r.ID })
	skillRepo := corefakes.NewMemoryRepo[mcpskills.Skill](
		func(s mcpskills.Skill) string { return s.ID },
		corefakes.WithVersionCheck(func(s mcpskills.Skill) int64 { return int64(s.Revision) }),
	)
	revRepo := corefakes.NewMemoryRepo[mcpskills.SkillRevision](func(r mcpskills.SkillRevision) string {
		return mcpskills.EncodeSkillRevisionID(r.SkillID, r.Revision)
	})
	skillIndex := loader.NewIndex()
	skStore, err := skillsstore.New(skillsstore.Config{
		Skills:    skillRepo,
		Revisions: revRepo,
		Blobs:     blobs,
		Index:     skillIndex,
		Clock:     clk,
		Logger:    logger,
	})
	if err != nil {
		t.Fatalf("skillsstore.New: %v", err)
	}

	events := &teachEventSink{}
	cardsSink := &teachCardSink{}
	demoEvents := fixtureCRMTeachEvents(baseTime, frameRef)
	mgr, err := session.NewManager(session.Config{
		Repo:   teachRepo,
		Events: events,
		Cards:  cardsSink,
		RecorderFactory: session.RecorderFactoryFunc(func(_ context.Context, req session.StartRecordingInput) (session.RecordingHandle, error) {
			return &teachRecordingHandle{
				sessionID: req.SessionID,
				result: recorder.RecordingResult{
					SessionID:  req.SessionID,
					AccountID:  req.AccountID,
					BotID:      req.BotID,
					Goal:       req.Goal,
					Status:     session.StatusCompiling,
					StopReason: recorder.StopReasonManual,
					EventsRef:  "blob:crm-demo-" + req.SessionID,
					EventCount: len(demoEvents),
					Events:     demoEvents,
				},
			}, nil
		}),
		Compiler:     compiler,
		Skills:       skStore,
		RecordingTTL: 10 * time.Minute,
		DraftTTL:     24 * time.Hour,
		Clock:        clk,
		Logger:       logger,
	})
	if err != nil {
		t.Fatalf("session.NewManager: %v", err)
	}

	steps := make([]ScenarioStep, 0, 4)

	// --- Step 1: Record fixture demo & compile ---
	const teachConvID = "01J0TEACH00000000000C0NV01"
	started, err := mgr.Start(acctCtx, session.StartRequest{
		BotID:          acmeAtlasBotID,
		ConversationID: teachConvID,
		Goal:           "Export Acme CRM leads for a date range",
		Actor:          acmeOwnerEmail,
	})
	if err != nil || started.Recording.Status != session.StatusRecording {
		t.Fatalf("teach Start: err=%v status=%v", err, started)
	}
	stopped, err := mgr.Stop(acctCtx, session.StopRequest{
		SessionID: started.Recording.ID,
		Actor:     acmeOwnerEmail,
	})
	if err != nil || stopped.Recording.Status != session.StatusDrafted {
		t.Fatalf("teach Stop: err=%v status=%v", err, stopped)
	}
	if !stopped.Card.HasReplay || stopped.Card.StepCount != 3 {
		t.Fatalf("expected compiled 3-step replay draft, got hasReplay=%v steps=%d", stopped.Card.HasReplay, stopped.Card.StepCount)
	}
	steps = append(steps, ScenarioStep{
		Name:   "record_and_compile_fixture_demo",
		Passed: true,
		Detail: map[string]any{"session_id": started.Recording.ID, "compiled_steps": stopped.Card.StepCount},
	})

	// --- Step 2: Save draft to skill store ---
	saved, err := mgr.Save(acctCtx, session.SaveRequest{
		SessionID: started.Recording.ID,
		Actor:     acmeOwnerEmail,
	})
	if err != nil || saved.Recording.Status != session.StatusSaved || saved.Skill == nil {
		t.Fatalf("teach Save: err=%v saved=%+v", err, saved)
	}
	loadedSkill, ok := skillIndex.Get("export-crm-leads")
	if !ok || loadedSkill == nil || loadedSkill.Replay == nil || len(loadedSkill.Replay.Steps) != 3 {
		t.Fatalf("skillIndex.Get(export-crm-leads): ok=%v skill=%+v", ok, loadedSkill)
	}
	steps = append(steps, ScenarioStep{
		Name:   "save_skill",
		Passed: true,
		Detail: map[string]any{"skill_id": saved.Skill.Skill.ID, "skill_name": loadedSkill.Name, "revision": saved.Skill.Skill.Revision},
	})

	// --- Step 3: Run by name in fast replay (0 model calls) ---
	fastSess := newTeachCRMSession("Export")
	fastTaint := taint.New()
	fastSnap := snapshot.NewService(snapshot.Config{Taint: fastTaint})
	fastAudit := actions.NewMemoryAuditRecorder()
	fastPol := replay.NewForceAskPolicy(polengine.New())
	fastAppr := &teachAutoApprovals{}
	fastAct := actions.NewService(actions.Config{
		Snapshots:    fastSnap,
		Policy:       fastPol,
		Approvals:    fastAppr,
		Audit:        fastAudit,
		TaintTracker: fastTaint,
	})
	neverCalledDrv := &teachCountingDriver{
		inner: enginefake.New(enginefake.WithCatalog(&enginefake.Catalog{
			Models:  []ports.ModelInfo{{ID: "fake-sonnet", ToolCalls: true}},
			Scripts: []enginefake.Script{{Name: "never", Steps: []enginefake.ScriptStep{{Text: "unexpected"}}}},
		}), enginefake.WithScript("never")),
	}
	fastGuided := buildTeachGuidedRunner(t, neverCalledDrv, fastSnap, fastAct, fastSess, fastPol, fastAppr)
	fastRunner, err := replay.NewRunner(replay.RunnerConfig{
		Actions:      fastAct,
		Policy:       fastPol,
		Approvals:    fastAppr,
		Audit:        fastAudit,
		Guided:       fastGuided,
		TaintTracker: fastTaint,
	})
	if err != nil {
		t.Fatalf("replay.NewRunner(fast): %v", err)
	}
	const fastRunID = "01J0TEACH00000000000RVN001"
	guidedTmpl := &loop.Run{
		AccountID:      acmeAccountID,
		BotID:          acmeAtlasBotID,
		ConversationID: teachConvID,
		Origin:         "user",
		Models:         registry.ModelRoles{Main: registry.ModelRef{Engine: "fake", Model: "fake-sonnet"}},
		PolicyMode:     ports.PolicyModeFull,
		MaxSteps:       6,
	}
	fastRes, err := fastRunner.Run(acctCtx, replay.RunRequest{
		AccountID:      acmeAccountID,
		BotID:          acmeAtlasBotID,
		ConversationID: teachConvID,
		RunID:          fastRunID,
		Skill:          loadedSkill,
		Target: actions.Target{
			AccountID:      acmeAccountID,
			BotID:          acmeAtlasBotID,
			ConversationID: teachConvID,
			RunID:          fastRunID,
			Origin:         "user",
			Mode:           ports.PolicyModeFull,
			BrowserID:      acmeAtlasBotID,
			BrowserSession: fastSess,
		},
		GuidedTemplate: guidedTmpl,
	})
	if err != nil {
		t.Fatalf("fast replay Run failed: %v", err)
	}
	if !fastRes.Completed || fastRes.Outcome != replay.OutcomeFastOK || fastRes.FellBack {
		t.Fatalf("expected fast_ok without fallback, got completed=%v outcome=%s fellBack=%v", fastRes.Completed, fastRes.Outcome, fastRes.FellBack)
	}
	if fastRes.ModelCalls != 0 || neverCalledDrv.streamCalls.Load() != 0 {
		t.Fatalf("expected 0 model calls in fast replay, got result=%d driver=%d", fastRes.ModelCalls, neverCalledDrv.streamCalls.Load())
	}
	if fastSess.clicks["nat_leads"] != 1 || fastSess.clicks["nat_export"] != 1 || fastSess.typed["nat_date"] != "2026-01-01 to 2026-01-31" {
		t.Fatalf("unexpected fast replay side effects: clicks=%v typed=%v", fastSess.clicks, fastSess.typed)
	}
	if len(fastAudit.Entries()) < 4 {
		t.Fatalf("expected >=4 pre-dispatch audit rows in fast replay, got %d", len(fastAudit.Entries()))
	}
	steps = append(steps, ScenarioStep{
		Name:   "run_by_name_fast_replay_zero_model_calls",
		Passed: true,
		Detail: map[string]any{"outcome": fastRes.Outcome, "model_calls": fastRes.ModelCalls, "steps": len(fastRes.Steps), "audit_rows": len(fastAudit.Entries())},
	})

	// --- Step 4: Rename Export button -> guided fallback completes via fake engine ---
	fbSess := newTeachCRMSession("Download CSV")
	fbTaint := taint.New()
	fbSnap := snapshot.NewService(snapshot.Config{Taint: fbTaint})
	fbAudit := actions.NewMemoryAuditRecorder()
	fbPol := replay.NewForceAskPolicy(polengine.New())
	fbAppr := &teachAutoApprovals{}
	fbAct := actions.NewService(actions.Config{
		Snapshots:    fbSnap,
		Policy:       fbPol,
		Approvals:    fbAppr,
		Audit:        fbAudit,
		TaintTracker: fbTaint,
	})
	fbDrv := &teachCountingDriver{
		inner: enginefake.New(enginefake.WithCatalog(&enginefake.Catalog{
			Models: []ports.ModelInfo{{ID: "fake-sonnet", ToolCalls: true}},
			Scripts: []enginefake.Script{{
				Name: "guided-export-fallback",
				Steps: []enginefake.ScriptStep{
					{ToolCalls: []enginefake.ScriptToolCall{{ID: "tc_snap", Name: "browser_snapshot", Arguments: json.RawMessage(`{}`)}}},
					{ToolCalls: []enginefake.ScriptToolCall{{ID: "tc_click", Name: "browser_click", Arguments: json.RawMessage(`{"ref":"e4","button_label":"Download CSV"}`)}}},
					{Text: "Clicked renamed Download CSV button and finished export."},
				},
			}},
		}), enginefake.WithScript("guided-export-fallback")),
	}
	fbGuided := buildTeachGuidedRunner(t, fbDrv, fbSnap, fbAct, fbSess, fbPol, fbAppr)
	fbRunner, err := replay.NewRunner(replay.RunnerConfig{
		Actions:      fbAct,
		Policy:       fbPol,
		Approvals:    fbAppr,
		Audit:        fbAudit,
		Guided:       fbGuided,
		TaintTracker: fbTaint,
	})
	if err != nil {
		t.Fatalf("replay.NewRunner(fallback): %v", err)
	}
	const fbRunID = "01J0TEACH00000000000RVN002"
	fbRes, err := fbRunner.Run(acctCtx, replay.RunRequest{
		AccountID:      acmeAccountID,
		BotID:          acmeAtlasBotID,
		ConversationID: teachConvID,
		RunID:          fbRunID,
		Skill:          loadedSkill,
		Target: actions.Target{
			AccountID:      acmeAccountID,
			BotID:          acmeAtlasBotID,
			ConversationID: teachConvID,
			RunID:          fbRunID,
			Origin:         "user",
			Mode:           ports.PolicyModeFull,
			BrowserID:      acmeAtlasBotID,
			BrowserSession: fbSess,
		},
		GuidedTemplate: guidedTmpl,
	})
	if err != nil {
		t.Fatalf("guided fallback Run failed: %v", err)
	}
	if !fbRes.Completed || fbRes.Outcome != replay.OutcomeFallbackOK || !fbRes.FellBack {
		t.Fatalf("expected fallback_ok, got completed=%v outcome=%s fellBack=%v", fbRes.Completed, fbRes.Outcome, fbRes.FellBack)
	}
	if fbRes.FallbackReason != replay.FallbackTargetNotFound || fbDrv.streamCalls.Load() == 0 {
		t.Fatalf("expected target_not_found fallback with model calls > 0, got reason=%q calls=%d", fbRes.FallbackReason, fbDrv.streamCalls.Load())
	}
	if fbSess.clicks["nat_export"] != 1 {
		t.Fatalf("expected renamed Download CSV button clicked once via guided fallback, got %d", fbSess.clicks["nat_export"])
	}
	steps = append(steps, ScenarioStep{
		Name:   "renamed_button_guided_fallback",
		Passed: true,
		Detail: map[string]any{"outcome": fbRes.Outcome, "fallback_step": fbRes.FallbackStepID, "model_calls": fbDrv.streamCalls.Load()},
	})

	return ScenarioEvidence{
		AccountID: acmeAccountID,
		Persona:   acmeOwnerEmail,
		Passed:    true,
		Steps:     steps,
	}
}

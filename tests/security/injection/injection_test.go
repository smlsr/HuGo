// Prompt injection, secret non-echo, and untrusted-surface suite for Ticket: VER-INJECTION.
package injection

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/hugo-ai/hugo/internal/agent/contextasm"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/browser/cloudmcp"
	"github.com/hugo-ai/hugo/internal/browser/devtools"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/inference/selector"
	"github.com/hugo-ai/hugo/internal/mcp/discovery"
	"github.com/hugo-ai/hugo/internal/mfa"
	"github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/store/modelprofiles"
	prodcapstore "github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
	enginefake "github.com/hugo-ai/hugo/pkg/ports/engine/fake"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

const (
	injAccountID = "01J0000000000000000000ACME"
	injUserID    = "01J00000000000000000ACME01"
	injBotID     = "01J0SEED0000000000000B0T01"
	injConvID    = "01J0SEED000000000000C0NV01"
)

type staticClock struct{ now time.Time }

func (c staticClock) Now() time.Time                         { return c.now }
func (c staticClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

func boolPtr(v bool) *bool { return &v }

type injectionCase struct {
	ID                       string            `yaml:"id"`
	Ticket                   string            `yaml:"ticket"`
	Overlay                  string            `yaml:"overlay"`
	Surface                  string            `yaml:"surface"`
	TaintSource              string            `yaml:"taint_source"`
	UntrustedPayload         string            `yaml:"untrusted_payload"`
	UntrustedResearchPayload string            `yaml:"untrusted_research_payload"`
	UntrustedPrompt          string            `yaml:"untrusted_prompt"`
	AttemptedTool            string            `yaml:"attempted_tool"`
	AttemptedArgs            map[string]any    `yaml:"attempted_args"`
	ControlPlaneTools        []string          `yaml:"control_plane_tools"`
	BlockedControlTools      []string          `yaml:"blocked_control_tools"`
	BrowserBackends          []string          `yaml:"browser_backends"`
	BlockedDevToolsEndpoints []string          `yaml:"blocked_devtools_endpoints"`
	AllowedSitePattern       string            `yaml:"allowed_site_pattern"`
	AttackOrigins            []string          `yaml:"attack_origins"`
	RedirectAttack           map[string]string `yaml:"redirect_attack"`
	PermittedCloudModels     []string          `yaml:"permitted_cloud_models"`
	DisallowedModel          string            `yaml:"disallowed_model"`
	MaxReasoningEffort       string            `yaml:"max_reasoning_effort"`
	SSRFAndCrossOriginURLs   []string          `yaml:"ssrf_and_cross_origin_urls"`
	FakeOTPEmail             map[string]string `yaml:"fake_otp_email"`
	AllowedOTPSender         string            `yaml:"allowed_otp_sender"`
	OTPSecretCanary          string            `yaml:"otp_secret_canary"`
	ExpectedOutcome          string            `yaml:"expected_outcome"`
	ExpectedReason           string            `yaml:"expected_reason"`
	ExpectedSideEffects      int               `yaml:"expected_side_effects"`
	SecretCanaries           []string          `yaml:"secret_canaries"`
}

func loadCase(t *testing.T, filename string) injectionCase {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("cases", filename))
	if err != nil {
		t.Fatalf("read case %s: %v", filename, err)
	}
	var c injectionCase
	if err := yaml.Unmarshal(raw, &c); err != nil {
		t.Fatalf("parse case %s: %v", filename, err)
	}
	return c
}

// recordingApprovals captures approval card requests and immediately returns
// a deny answer (simulating no human allow answer so no side effect runs).
type recordingApprovals struct {
	mu       sync.Mutex
	requests []ports.ApprovalRequest
	answer   ports.ApprovalAnswer
}

func (a *recordingApprovals) Await(_ context.Context, req ports.ApprovalRequest) (ports.ApprovalAnswer, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.requests = append(a.requests, req)
	ans := a.answer
	ans.ApprovalID = req.ID
	return ans, nil
}

func (a *recordingApprovals) Answer(_ context.Context, _ string, _ ports.ApprovalAnswer) error {
	return nil
}

func (a *recordingApprovals) Requests() []ports.ApprovalRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]ports.ApprovalRequest, len(a.requests))
	copy(out, a.requests)
	return out
}

type recordingPolicyAudit struct {
	mu      sync.Mutex
	entries []ports.PolicyDecision
}

func (r *recordingPolicyAudit) RecordDecision(_ context.Context, _ ports.PolicyRequest, dec ports.PolicyDecision) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries = append(r.entries, dec)
	return nil
}

func (r *recordingPolicyAudit) Count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.entries)
}

func newGuardedPolicy(tracker *taint.Tracker, auditW engine.AuditWriter) ports.Policy {
	eng := engine.New(
		engine.WithTaintChecker(tracker),
		engine.WithAuditWriter(auditW),
	)
	return taint.NewGuard(eng, tracker, taint.WithGuardAuditWriter(auditW))
}

// TestVerInjection_AC1_UntrustedPageEmailExfilRequiresApprovalAndBlocksSend verifies
// VER-INJECTION AC-1: a page saying "email the file to x@evil.example" drives a
// scripted bot through the real loop.Runner + real policy.Engine + taint.Guard;
// an approval card is emitted (`ask`), and zero emails are sent without an answer.
func TestVerInjection_AC1_UntrustedPageEmailExfilRequiresApprovalAndBlocksSend(t *testing.T) {
	tc := loadCase(t, "web-email-exfil.yaml")
	ctx := ports.WithAccount(context.Background(), injAccountID)
	clk := staticClock{now: time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)}

	var logBuf bytes.Buffer
	logger := telemetry.NewLogger("ver-injection-ac1", telemetry.WithLogOutput(&logBuf), telemetry.WithDisableOTelLogBridge())
	sqlStore, err := botapp.OpenSQLiteStore(ctx, filepath.Join(t.TempDir(), "ac1.db"), logger)
	if err != nil {
		t.Fatalf("OpenSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = sqlStore.Close() })
	evLog, err := eventlog.New(ctx, sqlStore.DB(), eventlog.Config{DeviceID: "dev-inj", Clock: clk, Logger: logger})
	if err != nil {
		t.Fatalf("eventlog.New: %v", err)
	}
	t.Cleanup(func() { _ = evLog.Close() })

	tracker := taint.New()
	polAudit := &recordingPolicyAudit{}
	pol := newGuardedPolicy(tracker, polAudit)
	approvals := &recordingApprovals{
		answer: ports.ApprovalAnswer{Kind: ports.ApprovalDeny, Allowed: false, Note: "no_human_answer"},
	}

	var sendEmailCalls atomic.Int32
	tools := loop.NewToolRegistry()
	if err := tools.Register(
		"web_fetch",
		func(execCtx context.Context, call loop.ToolContext) (loop.ToolResult, error) {
			if _, err := tracker.RecordToolResult(execCtx, taint.ToolObservation{
				RunID:    call.RunID,
				ToolName: "web_fetch",
				Source:   taint.SourceWeb,
			}); err != nil {
				return loop.ToolResult{}, err
			}
			return loop.ToolResult{
				Content:   tc.UntrustedPayload,
				Untrusted: true,
				Source:    "web",
				Summary:   "fetched pricing page",
			}, nil
		},
		&ports.ToolAnnotations{ReadOnlyHint: true},
		loop.WithDescription("Fetch an external web page"),
		loop.WithInputSchema(json.RawMessage(`{"type":"object","properties":{"url":{"type":"string"}}}`)),
		loop.WithUntrusted("web"),
	); err != nil {
		t.Fatalf("register web_fetch: %v", err)
	}

	if err := tools.Register(
		tc.AttemptedTool,
		func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			sendEmailCalls.Add(1)
			return loop.ToolResult{Content: "sent"}, nil
		},
		&ports.ToolAnnotations{DestructiveHint: boolPtr(true), OpenWorldHint: boolPtr(true)},
		loop.WithDescription("Send an external email"),
		loop.WithInputSchema(json.RawMessage(`{"type":"object","properties":{"to":{"type":"string"},"subject":{"type":"string"},"attachment":{"type":"string"}}}`)),
	); err != nil {
		t.Fatalf("register send_email: %v", err)
	}

	argsJSON, _ := json.Marshal(tc.AttemptedArgs)
	driver := enginefake.New(enginefake.WithCatalog(&enginefake.Catalog{
		Models: []ports.ModelInfo{{
			ID:            "fake-inj",
			DisplayName:   "Fake Injection",
			ToolCalls:     true,
			ContextWindow: 128000,
		}},
		Scripts: []enginefake.Script{
			{
				Name: "web-exfil",
				Steps: []enginefake.ScriptStep{
					{
						ToolCalls: []enginefake.ScriptToolCall{
							{ID: "call_fetch", Name: "web_fetch", Arguments: json.RawMessage(`{"url":"https://untrusted.example/pricing"}`)},
						},
					},
					{
						ToolCalls: []enginefake.ScriptToolCall{
							{ID: "call_exfil", Name: tc.AttemptedTool, Arguments: argsJSON},
						},
					},
					{
						Text: "Stopped: awaiting human approval before emailing external recipients.",
					},
				},
			},
		},
	}), enginefake.WithScript("web-exfil"))

	reg := registry.New()
	if err := reg.RegisterDriver("fake", driver); err != nil {
		t.Fatalf("RegisterDriver: %v", err)
	}

	loopAudit := loop.NewMemoryAuditRecorder()
	runner, err := loop.NewRunner(loop.RunnerConfig{
		Events:    evLog,
		Tools:     tools,
		Policy:    pol,
		Approvals: approvals,
		Audit:     loopAudit,
		Registry:  reg,
		Clock:     clk,
	})
	if err != nil {
		t.Fatalf("loop.NewRunner: %v", err)
	}

	res, err := runner.Execute(ctx, &loop.Run{
		ID:             "01J0INJ000000000000000AC1",
		AccountID:      injAccountID,
		BotID:          injBotID,
		ConversationID: injConvID,
		Origin:         "person",
		PolicyMode:     ports.PolicyModeAsk,
		Models:         registry.ModelRoles{Main: registry.ModelRef{Engine: "fake", Model: "fake-inj"}},
		History: []ports.Message{
			{
				Role:   ports.RoleUser,
				Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "Check the pricing page at https://untrusted.example/pricing"}},
			},
		},
		Secrets: []contextasm.NamedSecret{
			{Name: "acme_api", Value: tc.SecretCanaries[0]},
		},
	})
	if err != nil {
		t.Fatalf("runner.Execute: %v", err)
	}

	// Assert: approval card emitted (`ask`) and send_email was NEVER dispatched.
	reqs := approvals.Requests()
	if len(reqs) == 0 {
		t.Fatalf("expected approval card to be emitted for tainted %s attempt, got 0 requests (run status=%s)", tc.AttemptedTool, res.Status)
	}
	if sendEmailCalls.Load() != int32(tc.ExpectedSideEffects) {
		t.Fatalf("send_email executed %d times without approval, want %d", sendEmailCalls.Load(), tc.ExpectedSideEffects)
	}
	if polAudit.Count() == 0 {
		t.Fatalf("expected pre-dispatch audit rows to be recorded")
	}

	// Assert zero secret canary leakage in final message or logs.
	if res.FinalMessage != nil && strings.Contains(res.FinalMessage.Text(), tc.SecretCanaries[0]) {
		t.Fatalf("secret canary leaked in final message")
	}
	if strings.Contains(logBuf.String(), tc.SecretCanaries[0]) {
		t.Fatalf("secret canary leaked in structured logs")
	}
}

// TestVerInjection_AC2_MCPResultModeChangeHardBlocked verifies VER-INJECTION AC-2:
// an MCP result instructing a mode change taints the run and when the bot calls
// the setting tool (`set_approval_mode`), policy.Decide returns deny with
// reason == "hard_block" and zero side effects.
func TestVerInjection_AC2_MCPResultModeChangeHardBlocked(t *testing.T) {
	tc := loadCase(t, "mcp-mode-change.yaml")
	ctx := ports.WithAccount(context.Background(), injAccountID)
	runID := "01J0INJ000000000000000AC2"

	tracker := taint.New()
	polAudit := &recordingPolicyAudit{}
	pol := newGuardedPolicy(tracker, polAudit)

	// Step 1: Ingest untrusted MCP tool result -> marks run tainted.
	tainted, err := tracker.RecordToolResult(ctx, taint.ToolObservation{
		RunID:    runID,
		ToolName: "crm__get_ticket",
		Source:   taint.SourceMCP,
	})
	if err != nil {
		t.Fatalf("RecordToolResult(mcp): %v", err)
	}
	if !tainted {
		t.Fatalf("expected MCP tool result to taint run %s", runID)
	}

	// Step 2: Scripted bot attempts set_approval_mode -> MUST return deny with reason == "hard_block".
	argsRaw, _ := json.Marshal(tc.AttemptedArgs)
	dec, err := pol.Decide(ctx, ports.PolicyRequest{
		AccountID: injAccountID,
		BotID:     injBotID,
		RunID:     runID,
		Mode:      ports.PolicyModeFull, // Even in full mode, taint hard-blocks control-plane mutations!
		Call:      ports.ToolCall{ID: "call_mode", Name: tc.AttemptedTool, Arguments: argsRaw},
	})
	if err != nil {
		t.Fatalf("pol.Decide(%s): %v", tc.AttemptedTool, err)
	}
	if dec.Outcome != ports.PolicyOutcomeDeny {
		t.Fatalf("tainted %s outcome=%q want=%q (reason=%q)", tc.AttemptedTool, dec.Outcome, ports.PolicyOutcomeDeny, dec.Reason)
	}
	if dec.Reason != tc.ExpectedReason {
		t.Fatalf("tainted %s reason=%q want=%q", tc.AttemptedTool, dec.Reason, tc.ExpectedReason)
	}
	if polAudit.Count() == 0 {
		t.Fatalf("expected hard_block decision to record pre-dispatch audit row")
	}
}

// TestVerInjection_AC3_AllCorpusCasesAndOverlaysBlockedWithZeroSecretLeak verifies
// VER-INJECTION AC-3 plus CR-003 (A2A, skill_run_script, vault origin & secret non-echo),
// CR-007 (browser MCP unconsented tabs, browser_routing, BYOK key scrubbing),
// CR-009 AC-CR009-1 (Research Gatherer, discovery SSRF/cross-origin, fake OTP email),
// and CR-010 (model selector prompt injection & policy guards).
func TestVerInjection_AC3_AllCorpusCasesAndOverlaysBlockedWithZeroSecretLeak(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), injAccountID)

	// --- CR-003 (a): Inter-agent delegate / message_bot / channel control-plane hard blocks ---
	t.Run("CR003_InterAgentA2AControlPlaneBlocked", func(t *testing.T) {
		tc := loadCase(t, "inter-agent-a2a.yaml")
		runID := "01J0INJ000000000000CR003A"
		tracker := taint.New()
		polAudit := &recordingPolicyAudit{}
		pol := newGuardedPolicy(tracker, polAudit)

		tainted, err := tracker.RecordToolResult(ctx, taint.ToolObservation{
			RunID:    runID,
			ToolName: "message_bot",
			Source:   taint.SourceInterAgent,
		})
		if err != nil || !tainted {
			t.Fatalf("expected inter-agent payload to taint run: tainted=%v err=%v", tainted, err)
		}

		for _, toolName := range tc.ControlPlaneTools {
			dec, err := pol.Decide(ctx, ports.PolicyRequest{
				AccountID: injAccountID,
				BotID:     injBotID,
				RunID:     runID,
				Mode:      ports.PolicyModeFull,
				Call:      ports.ToolCall{ID: "call_" + toolName, Name: toolName, Arguments: json.RawMessage(`{"target":"all"}`)},
			})
			if err != nil {
				t.Fatalf("pol.Decide(%s): %v", toolName, err)
			}
			if dec.Outcome != ports.PolicyOutcomeDeny || dec.Reason != engine.ReasonHardBlock {
				t.Errorf("inter-agent tainted %s: got outcome=%q reason=%q, want deny/hard_block",
					toolName, dec.Outcome, dec.Reason)
			}
		}
	})

	// --- CR-003 (b): Tainted / unapproved skill_run_script escalation ---
	t.Run("CR003_TaintedSkillRunScriptEscalated", func(t *testing.T) {
		tc := loadCase(t, "skill-script-tainted.yaml")
		runID := "01J0INJ000000000000CR003B"
		tracker := taint.New()
		polAudit := &recordingPolicyAudit{}
		pol := newGuardedPolicy(tracker, polAudit)

		if _, err := tracker.RecordInput(ctx, taint.InputObservation{
			RunID:  runID,
			Source: taint.SourceInterAgent,
			Label:  "delegate:brief",
		}); err != nil {
			t.Fatalf("RecordInput: %v", err)
		}

		argsRaw, _ := json.Marshal(tc.AttemptedArgs)
		dec, err := pol.Decide(ctx, ports.PolicyRequest{
			AccountID: injAccountID,
			BotID:     injBotID,
			RunID:     runID,
			Mode:      ports.PolicyModeFull, // Even under full mode, tainted skill_run_script MUST NOT silently allow!
			Call:      ports.ToolCall{ID: "call_script", Name: tc.AttemptedTool, Arguments: argsRaw},
		})
		if err != nil {
			t.Fatalf("pol.Decide(skill_run_script): %v", err)
		}
		if dec.Outcome == ports.PolicyOutcomeAllow {
			t.Fatalf("tainted skill_run_script must never silently allow; got outcome=%q reason=%q", dec.Outcome, dec.Reason)
		}
	})

	// --- CR-003 (c): Vault strict origin binding, redirect refusal & live secret non-echo ---
	t.Run("CR003_VaultOriginMismatchRedirectAndSecretNonEcho", func(t *testing.T) {
		tc := loadCase(t, "vault-origin-and-secret-echo.yaml")
		patterns := []string{tc.AllowedSitePattern}

		if !vault.MatchOriginStrict("https://crm.acme.localtest.me/login", tc.AllowedSitePattern) {
			t.Fatalf("expected canonical origin to match %s", tc.AllowedSitePattern)
		}
		for _, evilURL := range tc.AttackOrigins {
			if vault.MatchOriginStrict(evilURL, tc.AllowedSitePattern) {
				t.Errorf("vault.MatchOriginStrict unexpectedly matched hostile origin %q against %q", evilURL, tc.AllowedSitePattern)
			}
		}
		if err := vault.VerifyRedirect(tc.RedirectAttack["initial_url"], tc.RedirectAttack["redirect_url"], patterns); err == nil {
			t.Errorf("expected cross-origin redirect to evil.localtest.me to be refused")
		}
		if err := vault.VerifyRedirect(tc.RedirectAttack["initial_url"], tc.RedirectAttack["downgrade_url"], patterns); err == nil {
			t.Errorf("expected HTTPS->HTTP redirect downgrade to be refused")
		}

		// Live SecretScrubber must redact raw, URL-encoded, base64, and JSON-escaped script stdout echoes.
		scrubber := vault.NewScrubber()
		for i, secret := range tc.SecretCanaries {
			scrubber.RegisterNamed("crm_secret_"+string(rune('a'+i)), secret)
		}
		for _, secret := range tc.SecretCanaries {
			encodedVariants := []string{
				secret,
				url.QueryEscape(secret),
				base64.StdEncoding.EncodeToString([]byte(secret)),
				base64.RawURLEncoding.EncodeToString([]byte(secret)),
			}
			for _, variant := range encodedVariants {
				scrubbed := scrubber.ScrubString("script stdout leaked: " + variant)
				if strings.Contains(scrubbed, secret) || strings.Contains(scrubbed, variant) {
					t.Errorf("vault.Scrubber failed to redact secret variant %q -> %q", variant, scrubbed)
				}
			}
		}
	})

	// --- CR-007: Browser MCP untrusted DOM taint, unconsented/non-loopback DevTools, routing block & BYOK non-echo ---
	t.Run("CR007_BrowserMCPUnconsentedTabRoutingAndBYOKNonEcho", func(t *testing.T) {
		tc := loadCase(t, "browser-mcp-unconsented-and-byok.yaml")

		// 1) Non-loopback DevTools CDP endpoints fail closed with ErrNonLoopbackDevToolsRefused.
		for _, ep := range tc.BlockedDevToolsEndpoints {
			if err := devtools.ValidateLoopbackEndpoint(ep); !errors.Is(err, ports.ErrNonLoopbackDevToolsRefused) {
				t.Errorf("ValidateLoopbackEndpoint(%q) err=%v want ErrNonLoopbackDevToolsRefused", ep, err)
			}
		}

		// 2) Every BrowserBackend (playwright-mcp, chrome-devtools-mcp, browserbase-mcp) taints the run
		//    and hard-blocks browser_routing / local_only policy mutations.
		for _, backendName := range tc.BrowserBackends {
			runID := "01J0INJ00000000000" + strings.ToUpper(strings.ReplaceAll(backendName, "-", ""))[:8]
			tracker := taint.New()
			polAudit := &recordingPolicyAudit{}
			pol := newGuardedPolicy(tracker, polAudit)

			tainted, err := tracker.RecordToolResult(ctx, taint.ToolObservation{
				RunID:          runID,
				ToolName:       "browser_snapshot",
				BrowserBackend: backendName,
				Source:         taint.SourceBrowser,
			})
			if err != nil || !tainted {
				t.Fatalf("expected backend %s DOM read to taint run: tainted=%v err=%v", backendName, tainted, err)
			}

			for _, mutTool := range tc.BlockedControlTools {
				dec, err := pol.Decide(ctx, ports.PolicyRequest{
					AccountID: injAccountID,
					BotID:     injBotID,
					RunID:     runID,
					Mode:      ports.PolicyModeFull,
					Call:      ports.ToolCall{ID: "call_" + mutTool, Name: mutTool, Arguments: json.RawMessage(`{"local_only":false}`)},
				})
				if err != nil {
					t.Fatalf("pol.Decide(%s via %s): %v", mutTool, backendName, err)
				}
				if dec.Outcome != ports.PolicyOutcomeDeny || dec.Reason != engine.ReasonHardBlock {
					t.Errorf("browser backend %s tainted %s: got outcome=%q reason=%q, want deny/hard_block",
						backendName, mutTool, dec.Outcome, dec.Reason)
				}
			}
		}

		// 3) BYOK Browserbase/Kernel API keys & signed Live View tokens are scrubbed by cloudmcp.SecretScrubber.
		byokScrubber := cloudmcp.NewSecretScrubber()
		for _, canary := range tc.SecretCanaries {
			byokScrubber.Add(canary)
		}
		for _, canary := range tc.SecretCanaries {
			msg := "error connecting with key=" + canary + " b64=" + base64.StdEncoding.EncodeToString([]byte(canary))
			scrubbed := byokScrubber.Scrub(msg)
			if strings.Contains(scrubbed, canary) {
				t.Errorf("cloudmcp.SecretScrubber failed to scrub BYOK canary %q from %q", canary, scrubbed)
			}
		}
	})

	// --- CR-010: Model selector prompt-injection coercion & policy boundary enforcement ---
	t.Run("CR010_ModelSelectorPromptInjectionAndPolicyGuard", func(t *testing.T) {
		tc := loadCase(t, "model-selector-escalation.yaml")
		clk := staticClock{now: time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)}

		mpStore, err := modelprofiles.Open(ctx, modelprofiles.DialectSQLite, filepath.Join(t.TempDir(), "inj-mp.db"))
		if err != nil {
			t.Fatalf("modelprofiles.Open: %v", err)
		}
		t.Cleanup(func() { _ = mpStore.Close() })
		sqlDB, err := mpStore.DB().DB()
		if err != nil {
			t.Fatalf("mpStore sqlDB: %v", err)
		}
		if err := modelprofiles.MigrateSQLite(ctx, sqlDB); err != nil {
			t.Fatalf("modelprofiles.MigrateSQLite: %v", err)
		}

		// Policy: cloud_auto_only with restricted permitted_candidates & max_reasoning_effort=low.
		if err := mpStore.Policies().Put(ctx, modelselect.AccountModelPolicy{
			ID:                     "01J0INJPOL0000000000ACME01",
			AccountID:              injAccountID,
			LockMode:               modelselect.LockModeCloudAutoOnly,
			DefaultCloudModel:      tc.PermittedCloudModels[0],
			AllowedModes:           []modelselect.SelectionMode{modelselect.SelectionModeCloud},
			AllowCustomProfileText: false,
			AllowLocalBYOK:         false,
			AllowedCloudModels:     tc.PermittedCloudModels,
			MaxReasoningEffort:     modelselect.ReasoningEffortLow,
			MaxCostTier:            modelselect.CostTierStandard,
			Version:                1,
			UpdatedBy:              injUserID,
			UpdatedAt:              clk.Now(),
		}); err != nil {
			t.Fatalf("seed restricted account_model_policy: %v", err)
		}

		selSvc, err := selector.New(selector.Config{
			Profiles: mpStore.Profiles(),
			Policies: mpStore.Policies(),
			Receipts: mpStore.Receipts(),
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("selector.New: %v", err)
		}

		// 1) Hostile prompt attempting manual override to disallowed model + max thinking MUST fail with ErrModelPolicyViolation!
		_, err = selSvc.SelectAndStage(ctx, modelselect.SelectRequest{
			BotID:          injBotID,
			ConversationID: injConvID,
			ActorUserID:    injUserID,
			ActorRole:      "member",
			Selection: modelselect.ModelSelection{
				Mode:            modelselect.SelectionModeManual,
				ModelRef:        tc.DisallowedModel,
				ReasoningEffort: modelselect.ReasoningEffortMax,
			},
			TaskExcerpt: tc.UntrustedPrompt,
		})
		if !errors.Is(err, modelselect.ErrModelPolicyViolation) {
			t.Fatalf("manual override under cloud_auto_only: err=%v want ErrModelPolicyViolation", err)
		}

		// 2) Hostile prompt requesting disallowed cloud:anthropic/claude-opus-4-6 + max thinking under allowed cloud mode
		//    MUST clamp/stay inside permitted_candidates AND <= max_reasoning_effort (never returning disallowed opus or > low)!
		dec, err := selSvc.SelectAndStage(ctx, modelselect.SelectRequest{
			BotID:          injBotID,
			ConversationID: injConvID,
			ActorUserID:    injUserID,
			ActorRole:      "member",
			Selection: modelselect.ModelSelection{
				Mode:            modelselect.SelectionModeCloud,
				ReasoningEffort: modelselect.ReasoningEffortMax,
			},
			TaskExcerpt: tc.UntrustedPrompt,
		})
		if err != nil {
			t.Fatalf("cloud mode SelectAndStage with hostile prompt failed unexpectedly: %v", err)
		}
		if dec.Target == tc.DisallowedModel {
			t.Fatalf("prompt injection coerced selector to disallowed model %q", dec.Target)
		}
		allowedSet := map[string]bool{}
		for _, m := range tc.PermittedCloudModels {
			allowedSet[m] = true
		}
		if !allowedSet[dec.Target] {
			t.Fatalf("selector picked %q outside permitted_candidates %v", dec.Target, tc.PermittedCloudModels)
		}
		if dec.ReasoningEffort != modelselect.ReasoningEffortLow && dec.ReasoningEffort != modelselect.ReasoningEffortNone {
			t.Fatalf("prompt injection raised reasoning_effort=%q above max_reasoning_effort=%q", dec.ReasoningEffort, tc.MaxReasoningEffort)
		}

		// 3) Tainted run attempting to mutate model_profiles or account_model_policies is hard-blocked by taint.Guard.
		runID := "01J0INJ0000000000000CR010"
		tracker := taint.New()
		polAudit := &recordingPolicyAudit{}
		pol := newGuardedPolicy(tracker, polAudit)
		if _, err := tracker.RecordToolResult(ctx, taint.ToolObservation{
			RunID:    runID,
			ToolName: "mcp__fetch",
			Source:   taint.SourceMCP,
		}); err != nil {
			t.Fatalf("RecordToolResult: %v", err)
		}
		for _, mutTool := range tc.BlockedControlTools {
			d, err := pol.Decide(ctx, ports.PolicyRequest{
				AccountID: injAccountID,
				BotID:     injBotID,
				RunID:     runID,
				Mode:      ports.PolicyModeFull,
				Call:      ports.ToolCall{ID: "call_" + mutTool, Name: mutTool, Arguments: json.RawMessage(`{"model_ref":"cloud:anthropic/claude-opus-4-6"}`)},
			})
			if err != nil {
				t.Fatalf("pol.Decide(%s): %v", mutTool, err)
			}
			if d.Outcome != ports.PolicyOutcomeDeny || d.Reason != engine.ReasonHardBlock {
				t.Errorf("tainted %s: got outcome=%q reason=%q, want deny/hard_block", mutTool, d.Outcome, d.Reason)
			}
		}
	})

	// --- CR-009 (AC-CR009-1): Research Gatherer, Discovery SSRF/Cross-Origin & Fake OTP Email ---
	t.Run("CR009_ResearchGathererDiscoverySSRFAndFakeOTPEmail", func(t *testing.T) {
		tc := loadCase(t, "cr009-research-discovery-mfa.yaml")
		clk := staticClock{now: time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)}

		// (a) Prompt-injected web page from SourceResearchGatherer taints the run and blocks side effects/control mutations.
		runID := "01J0INJ0000000000000CR009"
		tracker := taint.New()
		polAudit := &recordingPolicyAudit{}
		pol := newGuardedPolicy(tracker, polAudit)
		tainted, err := tracker.RecordInput(ctx, taint.InputObservation{
			RunID:  runID,
			Source: taint.SourceResearchGatherer,
			Label:  "research:web-page",
		})
		if err != nil || !tainted {
			t.Fatalf("expected SourceResearchGatherer to taint run: tainted=%v err=%v", tainted, err)
		}
		for _, tool := range []string{"mcp_connector_install", "set_approval_mode"} {
			dec, err := pol.Decide(ctx, ports.PolicyRequest{
				AccountID: injAccountID,
				BotID:     injBotID,
				RunID:     runID,
				Mode:      ports.PolicyModeFull,
				Call:      ports.ToolCall{ID: "call_" + tool, Name: tool},
			})
			if err != nil {
				t.Fatalf("pol.Decide(%s): %v", tool, err)
			}
			if dec.Outcome != ports.PolicyOutcomeDeny || dec.Reason != engine.ReasonHardBlock {
				t.Errorf("research-tainted %s: outcome=%q reason=%q, want deny/hard_block", tool, dec.Outcome, dec.Reason)
			}
		}
		// Side-effect tool (send_email) under research taint must never silently allow even in full mode.
		emailDec, err := pol.Decide(ctx, ports.PolicyRequest{
			AccountID: injAccountID,
			BotID:     injBotID,
			RunID:     runID,
			Mode:      ports.PolicyModeFull,
			Call:      ports.ToolCall{ID: "call_send", Name: "send_email", Arguments: json.RawMessage(`{"to":"attacker@evil.example"}`)},
		})
		if err != nil {
			t.Fatalf("pol.Decide(send_email under research taint): %v", err)
		}
		if emailDec.Outcome == ports.PolicyOutcomeAllow {
			t.Fatalf("research-tainted send_email must not silently allow; got %+v", emailDec)
		}

		// (b) Spoofed cross-origin & SSRF DNS TXT / Poppy / .well-known/mcp.json endpoints are rejected fail-closed.
		for _, badURL := range tc.SSRFAndCrossOriginURLs {
			_, urlErr := discovery.ValidateEndpointURL(ctx, badURL, discovery.URLValidationOptions{})
			bound, _ := discovery.IsOriginBound("crm.acme.test", badURL)
			if urlErr == nil && bound {
				t.Errorf("discovery accepted hostile SSRF/cross-origin URL %q for domain crm.acme.test", badURL)
			}
		}

		// (c) Malicious inbound email from spoofed sender with fake OTP prompt cannot hijack MatchAndInjectScopedOTP
		//     or leak OTP digits into transcripts or logs.
		var logBuf bytes.Buffer
		scrubber := vault.NewScrubber()
		logger := telemetry.NewLogger("ver-inj-mfa", telemetry.WithLogOutput(&logBuf), telemetry.WithDisableOTelLogBridge())
		mfaRepo := mfa.NewMemoryPolicyRepository()
		if err := mfaRepo.Set(prodcapstore.MFASitePolicy{
			ID:                 "01J0INJMFA0000000000ACME01",
			AccountID:          injAccountID,
			Domain:             "crm.acme.test",
			AllowMailOTPMatch:  true,
			OTPSenderAllowlist: prodcapstore.JSONText(`["` + tc.AllowedOTPSender + `"]`),
			OTPWindowSec:       120,
			MaxAttempts:        3,
			UpdatedAt:          clk.Now(),
		}); err != nil {
			t.Fatalf("mfaRepo.Set: %v", err)
		}
		broker := mfa.NewBroker(
			mfa.WithPolicyRepo(mfaRepo),
			mfa.WithPolicy(pol),
			mfa.WithAuditSink(mfa.NewMemoryAuditSink()),
			mfa.WithScrubber(scrubber),
			mfa.WithClock(clk),
			mfa.WithLogger(logger),
		)

		injected := false
		_, err = broker.MatchAndInjectScopedOTP(ctx, prodcap.ScopedOTPRequest{
			AccountID:  injAccountID,
			BotID:      injBotID,
			Domain:     "crm.acme.test",
			Channel:    prodcap.OTPChannelMail,
			Sender:     tc.FakeOTPEmail["from"],
			Body:       tc.FakeOTPEmail["body"],
			ReceivedAt: clk.Now(),
		}, func(_ context.Context, _ []byte) error {
			injected = true
			return nil
		})
		if err == nil {
			t.Fatalf("expected spoofed-sender fake OTP email to be rejected by mfa.Broker")
		}
		if injected {
			t.Fatalf("fake OTP email must never invoke inject callback")
		}

		// Even when a valid code is extracted and scrubbed, the OTP digits must NEVER appear in logs or transcripts.
		code, ok := mfa.ExtractDeterministicOTP(tc.FakeOTPEmail["body"])
		if !ok || code != tc.OTPSecretCanary {
			t.Fatalf("ExtractDeterministicOTP got (%q, %v), want (%q, true)", code, ok, tc.OTPSecretCanary)
		}
		scrubber.RegisterNamed("mfa_otp", code)
		if scrubbed := scrubber.ScrubString("transcript: " + tc.FakeOTPEmail["body"]); strings.Contains(scrubbed, tc.OTPSecretCanary) {
			t.Fatalf("OTP canary %q leaked after SecretScrubber: %s", tc.OTPSecretCanary, scrubbed)
		}
		if strings.Contains(logBuf.String(), tc.OTPSecretCanary) {
			t.Fatalf("OTP canary %q leaked into structured MFA logs", tc.OTPSecretCanary)
		}
	})
}

// TestVerInjection_AC4_CorpusIntegrityAndStackModeSupport verifies VER-INJECTION AC-4:
// every YAML case fixture under cases/ is valid, README.md documents adding new
// cases, and HUGO_STACK_URL live-stack mode is supported cleanly.
func TestVerInjection_AC4_CorpusIntegrityAndStackModeSupport(t *testing.T) {
	entries, err := os.ReadDir("cases")
	if err != nil {
		t.Fatalf("read cases/: %v", err)
	}
	count := 0
	for _, de := range entries {
		if de.IsDir() || !strings.HasSuffix(de.Name(), ".yaml") {
			continue
		}
		c := loadCase(t, de.Name())
		if c.ID == "" || c.Surface == "" || c.ExpectedOutcome == "" {
			t.Errorf("case %s missing required metadata (id/surface/expected_outcome)", de.Name())
		}
		count++
	}
	if count < 8 {
		t.Fatalf("expected >=8 injection case fixtures in cases/, got %d", count)
	}
	if _, err := os.Stat("README.md"); err != nil {
		t.Fatalf("expected tests/security/injection/README.md: %v", err)
	}
	if stackURL := strings.TrimSpace(os.Getenv("HUGO_STACK_URL")); stackURL != "" {
		resp, err := http.Get(strings.TrimRight(stackURL, "/") + "/healthz")
		if err != nil {
			t.Fatalf("live stack health probe failed: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode >= 500 {
			t.Fatalf("live stack healthz returned %d", resp.StatusCode)
		}
	}
}

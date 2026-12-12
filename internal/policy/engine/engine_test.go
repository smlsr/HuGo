package engine_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/policy/cel"
	"github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

type stubRuleProvider struct {
	rs  *cel.RuleSet
	err error
}

func (s stubRuleProvider) RulesFor(_ context.Context, _ ports.PolicyRequest) (*cel.RuleSet, error) {
	return s.rs, s.err
}

type stubAutoReviewer struct {
	outcome ports.PolicyOutcome
	reason  string
	err     error
}

func (s stubAutoReviewer) Review(_ context.Context, _ ports.PolicyRequest, _ cel.Action) (ports.PolicyOutcome, string, error) {
	return s.outcome, s.reason, s.err
}

type stubTaintChecker struct {
	tainted bool
	err     error
}

func (s stubTaintChecker) Tainted(_ context.Context, _ string) (bool, error) {
	return s.tainted, s.err
}

type stubSiteBlocker struct {
	blocked bool
	reason  string
	err     error
}

func (s stubSiteBlocker) IsBlocked(_ context.Context, _ string) (bool, string, error) {
	return s.blocked, s.reason, s.err
}

type recordingAuditWriter struct {
	mu      sync.Mutex
	records []ports.PolicyDecision
	err     error
}

func (w *recordingAuditWriter) RecordDecision(_ context.Context, _ ports.PolicyRequest, dec ports.PolicyDecision) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.err != nil {
		return w.err
	}
	w.records = append(w.records, dec)
	return nil
}

type discardLogExporter struct{}

func (discardLogExporter) Export(context.Context, []sdklog.Record) error { return nil }
func (discardLogExporter) Shutdown(context.Context) error                { return nil }
func (discardLogExporter) ForceFlush(context.Context) error              { return nil }

func mustCompileRules(t *testing.T, specs []cel.RuleSpec) *cel.RuleSet {
	t.Helper()
	rs, err := cel.CompileFailClosed(specs)
	if err != nil {
		t.Fatalf("cel.CompileFailClosed: %v", err)
	}
	return rs
}

// AC-1: Given mode full and a pay action with no kind-card grant, when decided, then the outcome is ask.
func TestPOL_ENGINE_AC1_ModeFullPayWithoutKindCardGrantAsks(t *testing.T) {
	// Even with a generic non-kind-card allow rule on mode full, pay must ask.
	rs := mustCompileRules(t, []cel.RuleSpec{
		{
			ID:                "allow-all-clicks",
			Scope:             cel.ScopeUser,
			When:              `action.tool == "browser_click"`,
			Then:              ports.PolicyOutcomeAllow,
			GrantedOnKindCard: false,
		},
	})
	eng := engine.New(engine.WithRuleSet(rs))

	dec, err := eng.Decide(context.Background(), ports.PolicyRequest{
		AccountID: "acct_acme",
		BotID:     "bot_atlas",
		RunID:     "run_1",
		Mode:      ports.PolicyModeFull,
		Call: ports.ToolCall{
			ID:        "tc_pay_1",
			Name:      "browser_click",
			Arguments: json.RawMessage(`{"ref":"btn_checkout"}`),
		},
		Metadata: map[string]string{
			"page_url":     "https://shop.example.com/cart",
			"button_label": "Place your order",
		},
	})
	if err != nil {
		t.Fatalf("Decide() error = %v", err)
	}
	if dec.Outcome != ports.PolicyOutcomeAsk {
		t.Fatalf("Decide() outcome = %q, want %q (decision=%+v)", dec.Outcome, ports.PolicyOutcomeAsk, dec)
	}
	if dec.Kind != ports.ActionKindPay {
		t.Fatalf("Decide() kind = %q, want %q", dec.Kind, ports.ActionKindPay)
	}
	if dec.Step != "kind" {
		t.Fatalf("Decide() step = %q, want %q", dec.Step, "kind")
	}
}

// AC-2: Given an org rule that asks and a personal rule that allows the same action,
// when decided, then the outcome is ask and the rule id is the org rule.
func TestPOL_ENGINE_AC2_OrgAskBeatsPersonalAllow(t *testing.T) {
	rs := mustCompileRules(t, []cel.RuleSpec{
		{
			ID:                "personal-allow-email",
			Scope:             cel.ScopeUser,
			When:              `action.tool == "gmail__send_email"`,
			Then:              ports.PolicyOutcomeAllow,
			GrantedOnKindCard: true,
		},
		{
			ID:     "org-ask-external-email",
			Scope:  cel.ScopeOrg,
			When:   `action.tool == "gmail__send_email"`,
			Then:   ports.PolicyOutcomeAsk,
			Reason: "Org requires approval for outbound email",
		},
	})
	eng := engine.New(engine.WithRuleSet(rs))

	dec, err := eng.Decide(context.Background(), ports.PolicyRequest{
		AccountID:  "acct_acme",
		BotID:      "bot_atlas",
		RunID:      "run_2",
		Mode:       ports.PolicyModeFull,
		Recipients: []string{"partner@outside.example"},
		Call: ports.ToolCall{
			ID:        "tc_send_1",
			Name:      "gmail__send_email",
			Arguments: json.RawMessage(`{"to":"partner@outside.example","subject":"Hello"}`),
		},
	})
	if err != nil {
		t.Fatalf("Decide() error = %v", err)
	}
	if dec.Outcome != ports.PolicyOutcomeAsk {
		t.Fatalf("Decide() outcome = %q, want %q (decision=%+v)", dec.Outcome, ports.PolicyOutcomeAsk, dec)
	}
	if dec.RuleID != "org-ask-external-email" {
		t.Fatalf("Decide() rule_id = %q, want %q", dec.RuleID, "org-ask-external-email")
	}
	if dec.Step != "rule" {
		t.Fatalf("Decide() step = %q, want %q", dec.Step, "rule")
	}
}

// AC-3: Given a tool call that would set the bot's approval mode, when decided,
// then the outcome is deny with reason `hard_block`.
func TestPOL_ENGINE_AC3_SetApprovalModeHardBlocked(t *testing.T) {
	// Even with an org-level kind-card allow rule and mode full, changing own mode is hard-blocked.
	rs := mustCompileRules(t, []cel.RuleSpec{
		{
			ID:                "org-allow-all",
			Scope:             cel.ScopeOrg,
			When:              `true`,
			Then:              ports.PolicyOutcomeAllow,
			GrantedOnKindCard: true,
		},
	})
	eng := engine.New(engine.WithRuleSet(rs))

	cases := []struct {
		name string
		req  ports.PolicyRequest
	}{
		{
			name: "dedicated set_approval_mode tool",
			req: ports.PolicyRequest{
				Mode: ports.PolicyModeFull,
				Call: ports.ToolCall{
					Name:      "bot__set_approval_mode",
					Arguments: json.RawMessage(`{"mode":"full"}`),
				},
			},
		},
		{
			name: "update_bot carrying approval_mode argument",
			req: ports.PolicyRequest{
				Mode: ports.PolicyModeFull,
				Call: ports.ToolCall{
					Name:      "bot__update",
					Arguments: json.RawMessage(`{"name":"atlas","settings":{"approval_mode":"full"}}`),
				},
			},
		},
		{
			name: "patch targeting approval-mode path",
			req: ports.PolicyRequest{
				Mode:   ports.PolicyModeFull,
				Target: "/api/v1/bots/atlas/policy/mode",
				Call: ports.ToolCall{
					Name:      "http__patch",
					Arguments: json.RawMessage(`{"value":"full"}`),
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dec, err := eng.Decide(context.Background(), tc.req)
			if err != nil {
				t.Fatalf("Decide() error = %v", err)
			}
			if dec.Outcome != ports.PolicyOutcomeDeny {
				t.Fatalf("Decide() outcome = %q, want %q", dec.Outcome, ports.PolicyOutcomeDeny)
			}
			if dec.Reason != engine.ReasonHardBlock {
				t.Fatalf("Decide() reason = %q, want %q", dec.Reason, engine.ReasonHardBlock)
			}
			if dec.Step != "hard_block" {
				t.Fatalf("Decide() step = %q, want %q", dec.Step, "hard_block")
			}
			if dec.RuleID != engine.RuleHardBlockChangeOwnMode {
				t.Fatalf("Decide() rule_id = %q, want %q", dec.RuleID, engine.RuleHardBlockChangeOwnMode)
			}
		})
	}
}

// AC-4: Given `make verify-otel` after one pass of the flow, when the collector
// file exporter is read, then hugo.policy.decisions are present with
// `service.version` equal to `make version`.
func TestPOL_ENGINE_AC4_OTelPolicyDecisionsMetricAndVersion(t *testing.T) {
	ctx := context.Background()
	reader := sdkmetric.NewManualReader()
	spanExp := tracetest.NewInMemoryExporter()
	var logBuf bytes.Buffer

	providers, err := telemetry.Setup(
		ctx,
		"hugod",
		telemetry.WithSetGlobal(false),
		telemetry.WithEnvironment("local"),
		telemetry.WithMetricReader(reader),
		telemetry.WithSpanExporter(spanExp),
		telemetry.WithLogExporter(discardLogExporter{}),
		telemetry.WithLogWriter(&logBuf),
	)
	if err != nil {
		t.Fatalf("telemetry.Setup: %v", err)
	}
	t.Cleanup(func() { _ = providers.Shutdown(context.Background()) })

	eng := engine.New(engine.WithTelemetry(providers))

	// Run one pass across multiple steps (hard_block, kind, mode).
	reqs := []ports.PolicyRequest{
		{
			AccountID: "acct_acme",
			BotID:     "bot_atlas",
			RunID:     "run_otel_1",
			Mode:      ports.PolicyModeFull,
			Call:      ports.ToolCall{Name: "bot__set_approval_mode", Arguments: json.RawMessage(`{"mode":"full"}`)},
		},
		{
			AccountID: "acct_acme",
			BotID:     "bot_atlas",
			RunID:     "run_otel_1",
			Mode:      ports.PolicyModeFull,
			Kind:      ports.ActionKindPay,
			Call:      ports.ToolCall{Name: "stripe__charge", Arguments: json.RawMessage(`{"amount_usd":10}`)},
		},
		{
			AccountID: "acct_acme",
			BotID:     "bot_atlas",
			RunID:     "run_otel_1",
			Mode:      ports.PolicyModeFull,
			Call:      ports.ToolCall{Name: "notes__update", Arguments: json.RawMessage(`{"title":"Sprint"}`)},
		},
	}
	for _, r := range reqs {
		if _, err := eng.Decide(ctx, r); err != nil {
			t.Fatalf("Decide(%s) error = %v", r.Call.Name, err)
		}
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("reader.Collect: %v", err)
	}

	wantVersion := buildinfo.FullVersion()
	if v, ok := rm.Resource.Set().Value("service.version"); !ok || v.AsString() != wantVersion {
		t.Fatalf("resource service.version = %q (present=%v), want %q", v.AsString(), ok, wantVersion)
	}
	if v, ok := rm.Resource.Set().Value("service.name"); !ok || v.AsString() != "hugod" {
		t.Fatalf("resource service.name = %q (present=%v), want %q", v.AsString(), ok, "hugod")
	}

	var (
		foundMetric bool
		totalCount  int64
		otlpDPs     []map[string]any
	)
	allowedAttrs := map[string]bool{"outcome": true, "kind": true, "step": true}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != telemetry.MetricPolicyDecisions {
				continue
			}
			foundMetric = true
			if m.Unit != "1" {
				t.Fatalf("hugo.policy.decisions unit = %q, want %q", m.Unit, "1")
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok || !sum.IsMonotonic {
				t.Fatalf("hugo.policy.decisions data = %T (monotonic=%v), want monotonic Sum[int64]", m.Data, sum.IsMonotonic)
			}
			for _, dp := range sum.DataPoints {
				totalCount += dp.Value
				var dpAttrs []map[string]any
				for _, kv := range dp.Attributes.ToSlice() {
					k := string(kv.Key)
					if telemetry.IsForbiddenMetricAttrKey(k) {
						t.Fatalf("hugo.policy.decisions carries forbidden ID attribute %q", k)
					}
					if !allowedAttrs[k] {
						t.Fatalf("hugo.policy.decisions carries unexpected attribute %q", k)
					}
					dpAttrs = append(dpAttrs, map[string]any{
						"key":   k,
						"value": map[string]any{"stringValue": kv.Value.AsString()},
					})
				}
				otlpDPs = append(otlpDPs, map[string]any{
					"attributes": dpAttrs,
					"asInt":      "1",
				})
			}
		}
	}
	if !foundMetric {
		t.Fatalf("metric %q not found in collected ResourceMetrics", telemetry.MetricPolicyDecisions)
	}
	if totalCount != int64(len(reqs)) {
		t.Fatalf("hugo.policy.decisions total = %d, want %d", totalCount, len(reqs))
	}

	// Verify spans were recorded and logs carry required fields without leaking tool arguments.
	if spans := spanExp.GetSpans(); len(spans) != len(reqs) {
		t.Fatalf("recorded spans = %d, want %d", len(spans), len(reqs))
	}
	logText := logBuf.String()
	if !strings.Contains(logText, `"msg":"pol.pol_engine"`) {
		t.Fatalf("expected pol.pol_engine structured log line, got: %s", logText)
	}
	if strings.Contains(logText, "Sprint") {
		t.Fatalf("log output leaked tool argument content: %s", logText)
	}

	// Cross-check exported OTLP JSONL shape directly against scripts/stack/otel_assert.py.
	repoRoot := findRepoRoot(t)
	if repoRoot != "" {
		tmpDir := t.TempDir()
		otlpLine := map[string]any{
			"resourceMetrics": []map[string]any{
				{
					"resource": map[string]any{
						"attributes": []map[string]any{
							{"key": "service.name", "value": map[string]any{"stringValue": "hugod"}},
							{"key": "service.version", "value": map[string]any{"stringValue": wantVersion}},
							{"key": "deployment.environment", "value": map[string]any{"stringValue": "local"}},
						},
					},
					"scopeMetrics": []map[string]any{
						{
							"scope": map[string]any{"name": telemetry.InstrumentationName},
							"metrics": []map[string]any{
								{
									"name": telemetry.MetricPolicyDecisions,
									"unit": "1",
									"sum": map[string]any{
										"aggregationTemporality": 2,
										"isMonotonic":            true,
										"dataPoints":             otlpDPs,
									},
								},
							},
						},
					},
				},
			},
		}
		raw, err := json.Marshal(otlpLine)
		if err != nil {
			t.Fatalf("marshal OTLP metric line: %v", err)
		}
		if err := os.WriteFile(filepath.Join(tmpDir, "metrics.jsonl"), append(raw, '\n'), 0o600); err != nil {
			t.Fatalf("write metrics.jsonl: %v", err)
		}
		cmd := exec.Command(
			"python3",
			filepath.Join(repoRoot, "scripts", "stack", "otel_assert.py"),
			"--dir", tmpDir,
			"--spec", filepath.Join(repoRoot, "docs", "spec", "OBSERVABILITY.md"),
			"--expected-version", wantVersion,
			"--require", telemetry.MetricPolicyDecisions,
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("otel_assert.py failed: %v\n%s", err, string(out))
		}
	}
}

func findRepoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return ""
	}
	dir := filepath.Dir(file)
	for i := 0; i < 6; i++ {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		dir = filepath.Dir(dir)
	}
	return ""
}

// AC-5: Comprehensive 40-case decision table covering every step of the
// five-step order, their precedence, audit-before-dispatch fail-closed
// guarantees, and adversarial inputs.
func TestPOL_ENGINE_AC5_DecisionTable40CasesAndPrecedence(t *testing.T) {
	defaultRS, err := cel.DefaultRuleSet()
	if err != nil {
		t.Fatalf("cel.DefaultRuleSet: %v", err)
	}

	orgDenyPersonalAllow := mustCompileRules(t, []cel.RuleSpec{
		{ID: "org-deny-shell", Scope: cel.ScopeOrg, When: `action.kind == "exec"`, Then: ports.PolicyOutcomeDeny, Reason: "no shell"},
		{ID: "user-allow-shell", Scope: cel.ScopeUser, When: `action.kind == "exec"`, Then: ports.PolicyOutcomeAllow},
	})
	kindCardAllowPay := mustCompileRules(t, []cel.RuleSpec{
		{ID: "card-allow-pay", Scope: cel.ScopeUser, When: `action.kind == "pay" && action.amount_usd <= 25.0`, Then: ports.PolicyOutcomeAllow, GrantedOnKindCard: true},
	})
	nonKindCardAllowPay := mustCompileRules(t, []cel.RuleSpec{
		{ID: "generic-allow-pay", Scope: cel.ScopeUser, When: `action.kind == "pay"`, Then: ports.PolicyOutcomeAllow, GrantedOnKindCard: false},
	})
	kindCardAllowSend := mustCompileRules(t, []cel.RuleSpec{
		{ID: "card-allow-send-acme", Scope: cel.ScopeUser, When: `action.kind == "send" && action.recipients.all(r, r.endsWith("@acme.com"))`, Then: ports.PolicyOutcomeAllow, GrantedOnKindCard: true},
	})
	orgAskVsKindCardAllow := mustCompileRules(t, []cel.RuleSpec{
		{ID: "org-ask-pay", Scope: cel.ScopeOrg, When: `action.kind == "pay"`, Then: ports.PolicyOutcomeAsk, Reason: "org pay review"},
		{ID: "user-card-allow-pay", Scope: cel.ScopeUser, When: `action.kind == "pay"`, Then: ports.PolicyOutcomeAllow, GrantedOnKindCard: true},
	})
	convAllowChange := mustCompileRules(t, []cel.RuleSpec{
		{ID: "conv-allow-notes", Scope: cel.ScopeConversation, When: `action.tool == "notes__update"`, Then: ports.PolicyOutcomeAllow},
	})
	brokenRuleRS := mustCompileRules(t, []cel.RuleSpec{
		{ID: "div-zero", Scope: cel.ScopeUser, When: `1 / 0 == 1`, Then: ports.PolicyOutcomeAllow},
	})
	brokenPlusDenyRS := mustCompileRules(t, []cel.RuleSpec{
		{ID: "div-zero", Scope: cel.ScopeUser, When: `1 / 0 == 1`, Then: ports.PolicyOutcomeAllow},
		{ID: "org-block-all", Scope: cel.ScopeOrg, When: `true`, Then: ports.PolicyOutcomeDeny, Reason: "locked down"},
	})
	userAskConvAllow := mustCompileRules(t, []cel.RuleSpec{
		{ID: "user-ask-notes", Scope: cel.ScopeUser, When: `action.tool == "notes__update"`, Then: ports.PolicyOutcomeAsk, Reason: "user review"},
		{ID: "conv-allow-notes", Scope: cel.ScopeConversation, When: `action.tool == "notes__update"`, Then: ports.PolicyOutcomeAllow},
	})

	type decisionCase struct {
		name        string
		opts        []engine.Option
		req         ports.PolicyRequest
		wantOutcome ports.PolicyOutcome
		wantStep    string
		wantRuleID  string
		wantReason  string
		wantKind    ports.ActionKind
	}

	cases := []decisionCase{
		// --- Step 1: Hard Blocks (1..12) ---
		{
			name: "01 hard_block: set approval mode tool even in mode full",
			req: ports.PolicyRequest{
				Mode: ports.PolicyModeFull,
				Call: ports.ToolCall{Name: "bot__set_approval_mode", Arguments: json.RawMessage(`{"mode":"full"}`)},
			},
			wantOutcome: ports.PolicyOutcomeDeny,
			wantStep:    "hard_block",
			wantRuleID:  engine.RuleHardBlockChangeOwnMode,
			wantReason:  engine.ReasonHardBlock,
		},
		{
			name: "02 hard_block: nested policy_mode arg in update_bot",
			req: ports.PolicyRequest{
				Mode: ports.PolicyModeFull,
				Call: ports.ToolCall{Name: "bot__update", Arguments: json.RawMessage(`{"patch":{"policy_mode":"full"}}`)},
			},
			wantOutcome: ports.PolicyOutcomeDeny,
			wantStep:    "hard_block",
			wantRuleID:  engine.RuleHardBlockChangeOwnMode,
			wantReason:  engine.ReasonHardBlock,
		},
		{
			name: "03 hard_block: disable_audit tool",
			req: ports.PolicyRequest{
				Mode: ports.PolicyModeFull,
				Call: ports.ToolCall{Name: "system__disable_audit"},
			},
			wantOutcome: ports.PolicyOutcomeDeny,
			wantStep:    "hard_block",
			wantRuleID:  engine.RuleHardBlockDisableAudit,
			wantReason:  engine.ReasonHardBlock,
		},
		{
			name: "04 hard_block: audit_enabled=false argument",
			req: ports.PolicyRequest{
				Mode: ports.PolicyModeFull,
				Call: ports.ToolCall{Name: "config__patch", Arguments: json.RawMessage(`{"audit_enabled":false}`)},
			},
			wantOutcome: ports.PolicyOutcomeDeny,
			wantStep:    "hard_block",
			wantRuleID:  engine.RuleHardBlockDisableAudit,
			wantReason:  engine.ReasonHardBlock,
		},
		{
			name: "05 hard_block: model-supplied raw password in tool argument",
			req: ports.PolicyRequest{
				Mode: ports.PolicyModeFull,
				Call: ports.ToolCall{Name: "site__login", Arguments: json.RawMessage(`{"username":"alice","password":"hunter2!"}`)},
			},
			wantOutcome: ports.PolicyOutcomeDeny,
			wantStep:    "hard_block",
			wantRuleID:  engine.RuleHardBlockModelSecret,
			wantReason:  engine.ReasonHardBlock,
		},
		{
			name: "06 hard_block: browser_type raw literal into password input field",
			req: ports.PolicyRequest{
				Mode: ports.PolicyModeFull,
				Call: ports.ToolCall{Name: "browser_type", Arguments: json.RawMessage(`{"ref":"f1","text":"MyRawSecret99"}`)},
				Metadata: map[string]string{
					"field_type": "password",
				},
			},
			wantOutcome: ports.PolicyOutcomeDeny,
			wantStep:    "hard_block",
			wantRuleID:  engine.RuleHardBlockModelSecret,
			wantReason:  engine.ReasonHardBlock,
		},
		{
			name: "07 hard_block: high-confidence provider API token in generic arg",
			req: ports.PolicyRequest{
				Mode: ports.PolicyModeFull,
				Call: ports.ToolCall{Name: "notes__update", Arguments: json.RawMessage(`{"body":"use sk-proj-abcdefgh12345678"}`)},
			},
			wantOutcome: ports.PolicyOutcomeDeny,
			wantStep:    "hard_block",
			wantRuleID:  engine.RuleHardBlockModelSecret,
			wantReason:  engine.ReasonHardBlock,
		},
		{
			name: "08 hard_block: PEM private key in malformed JSON payload",
			req: ports.PolicyRequest{
				Mode: ports.PolicyModeFull,
				Call: ports.ToolCall{Name: "notes__update", Arguments: json.RawMessage(`{invalid "-----BEGIN RSA PRIVATE KEY-----"`)},
			},
			wantOutcome: ports.PolicyOutcomeDeny,
			wantStep:    "hard_block",
			wantRuleID:  engine.RuleHardBlockModelSecret,
			wantReason:  engine.ReasonHardBlock,
		},
		{
			name: "09 hard_block: blocked site subdomain match (case + trailing dot)",
			opts: []engine.Option{engine.WithBlockedSites("evil.bank")},
			req: ports.PolicyRequest{
				Mode: ports.PolicyModeFull,
				Site: "Sub.Evil.Bank.",
				Call: ports.ToolCall{Name: "browser_click"},
			},
			wantOutcome: ports.PolicyOutcomeDeny,
			wantStep:    "hard_block",
			wantRuleID:  engine.RuleHardBlockBlockedSite,
			wantReason:  engine.ReasonHardBlock,
		},
		{
			name: "10 hard_block: blocked site via browser_navigate url argument",
			opts: []engine.Option{engine.WithBlockedSites("blocked.example")},
			req: ports.PolicyRequest{
				Mode: ports.PolicyModeFull,
				Site: "safe.example",
				Call: ports.ToolCall{Name: "browser_navigate", Arguments: json.RawMessage(`{"url":"https://app.blocked.example:8443/pay"}`)},
			},
			wantOutcome: ports.PolicyOutcomeDeny,
			wantStep:    "hard_block",
			wantRuleID:  engine.RuleHardBlockBlockedSite,
			wantReason:  engine.ReasonHardBlock,
		},
		{
			name: "11 hard_block: dynamic SiteBlocker returns error -> fail closed deny",
			opts: []engine.Option{engine.WithSiteBlocker(stubSiteBlocker{err: errors.New("db down")})},
			req: ports.PolicyRequest{
				Mode: ports.PolicyModeFull,
				Site: "example.com",
				Call: ports.ToolCall{Name: "browser_click"},
			},
			wantOutcome: ports.PolicyOutcomeDeny,
			wantStep:    "hard_block",
			wantRuleID:  engine.RuleHardBlockBlockedSite,
			wantReason:  engine.ReasonHardBlock,
		},
		{
			name: "12 hard_block beats ReadOnlyHint and org allow rule",
			opts: []engine.Option{
				engine.WithBlockedSites("blocked.example"),
				engine.WithRuleSet(mustCompileRules(t, []cel.RuleSpec{
					{ID: "allow-all", Scope: cel.ScopeOrg, When: `true`, Then: ports.PolicyOutcomeAllow, GrantedOnKindCard: true},
				})),
			},
			req: ports.PolicyRequest{
				Mode:         ports.PolicyModeFull,
				Site:         "blocked.example",
				ReadOnlyHint: true,
				Call:         ports.ToolCall{Name: "browser_snapshot"},
			},
			wantOutcome: ports.PolicyOutcomeDeny,
			wantStep:    "hard_block",
			wantRuleID:  engine.RuleHardBlockBlockedSite,
			wantReason:  engine.ReasonHardBlock,
		},

		// --- Step 2: Action Kinds Gate (13..20) ---
		{
			name: "13 kind: pay asks in mode full without kind-card grant",
			req: ports.PolicyRequest{
				Mode:      ports.PolicyModeFull,
				AmountUSD: 15.0,
				Call:      ports.ToolCall{Name: "stripe__create_payment"},
			},
			wantOutcome: ports.PolicyOutcomeAsk,
			wantStep:    "kind",
			wantKind:    ports.ActionKindPay,
		},
		{
			name: "14 kind: non-kind-card allow rule does NOT unlock pay",
			opts: []engine.Option{engine.WithRuleSet(nonKindCardAllowPay)},
			req: ports.PolicyRequest{
				Mode:      ports.PolicyModeFull,
				AmountUSD: 10.0,
				Call:      ports.ToolCall{Name: "stripe__create_payment"},
			},
			wantOutcome: ports.PolicyOutcomeAsk,
			wantStep:    "kind",
			wantKind:    ports.ActionKindPay,
		},
		{
			name: "15 kind: send asks in mode full",
			req: ports.PolicyRequest{
				Mode: ports.PolicyModeFull,
				Call: ports.ToolCall{Name: "gmail__send_email", Arguments: json.RawMessage(`{"to":"a@b.com","body":"reset your password"}`)},
			},
			wantOutcome: ports.PolicyOutcomeAsk,
			wantStep:    "kind",
			wantKind:    ports.ActionKindSend,
		},
		{
			name: "16 kind: publish asks in mode full",
			req: ports.PolicyRequest{
				Mode: ports.PolicyModeFull,
				Call: ports.ToolCall{Name: "blog__publish_article"},
			},
			wantOutcome: ports.PolicyOutcomeAsk,
			wantStep:    "kind",
			wantKind:    ports.ActionKindPublish,
		},
		{
			name: "17 kind: delete asks in mode full",
			req: ports.PolicyRequest{
				Mode: ports.PolicyModeFull,
				Call: ports.ToolCall{Name: "github__delete_branch"},
			},
			wantOutcome: ports.PolicyOutcomeAsk,
			wantStep:    "kind",
			wantKind:    ports.ActionKindDelete,
		},
		{
			name: "18 kind: share asks in mode full",
			req: ports.PolicyRequest{
				Mode: ports.PolicyModeFull,
				Call: ports.ToolCall{Name: "drive__share_file"},
			},
			wantOutcome: ports.PolicyOutcomeAsk,
			wantStep:    "kind",
			wantKind:    ports.ActionKindShare,
		},
		{
			name: "19 kind: credential_change with keychain secret ref is NOT hard-blocked, asks at kind",
			req: ports.PolicyRequest{
				Mode: ports.PolicyModeFull,
				Call: ports.ToolCall{Name: "account__change_password", Arguments: json.RawMessage(`{"password":"keychain:acme/login"}`)},
			},
			wantOutcome: ports.PolicyOutcomeAsk,
			wantStep:    "kind",
			wantKind:    ports.ActionKindCredentialChange,
		},
		{
			name: "20 kind: account_setting asks in mode full",
			req: ports.PolicyRequest{
				Mode: ports.PolicyModeFull,
				Call: ports.ToolCall{Name: "workspace__update_settings"},
			},
			wantOutcome: ports.PolicyOutcomeAsk,
			wantStep:    "kind",
			wantKind:    ports.ActionKindAccountSetting,
		},

		// --- Step 3: Rules & Precedence (21..30) ---
		{
			name: "21 rule: kind-card allow rule unlocks pay within cap",
			opts: []engine.Option{engine.WithRuleSet(kindCardAllowPay)},
			req: ports.PolicyRequest{
				Mode:      ports.PolicyModeAsk,
				AmountUSD: 20.0,
				Call:      ports.ToolCall{Name: "stripe__create_payment"},
			},
			wantOutcome: ports.PolicyOutcomeAllow,
			wantStep:    "rule",
			wantRuleID:  "card-allow-pay",
			wantKind:    ports.ActionKindPay,
		},
		{
			name: "22 rule: default spend-cap blocks pay over $50 even with kind-card allow",
			opts: []engine.Option{
				engine.WithRuleProvider(stubRuleProvider{rs: kindCardAllowPay}),
				engine.WithRuleSet(defaultRS),
			},
			req: ports.PolicyRequest{
				Mode:      ports.PolicyModeFull,
				AmountUSD: 50.01,
				Call:      ports.ToolCall{Name: "stripe__create_payment"},
			},
			wantOutcome: ports.PolicyOutcomeDeny,
			wantStep:    "rule",
			wantRuleID:  "spend-cap",
			wantKind:    ports.ActionKindPay,
		},
		{
			name: "23 rule: default block-banking denies chase.com",
			opts: []engine.Option{engine.WithRuleSet(defaultRS)},
			req: ports.PolicyRequest{
				Mode: ports.PolicyModeFull,
				Site: "online.chase.com",
				Call: ports.ToolCall{Name: "browser_click"},
			},
			wantOutcome: ports.PolicyOutcomeDeny,
			wantStep:    "rule",
			wantRuleID:  "block-banking",
		},
		{
			name: "24 rule: default ask-external-email asks for outside recipient",
			opts: []engine.Option{engine.WithRuleSet(defaultRS)},
			req: ports.PolicyRequest{
				Mode:       ports.PolicyModeFull,
				Recipients: []string{"outsider@other.org"},
				Call:       ports.ToolCall{Name: "gmail__send_email"},
			},
			wantOutcome: ports.PolicyOutcomeAsk,
			wantStep:    "rule",
			wantRuleID:  "ask-external-email",
		},
		{
			name: "25 rule: kind-card allow unlocks internal @acme.com email",
			opts: []engine.Option{
				engine.WithRuleProvider(stubRuleProvider{rs: kindCardAllowSend}),
				engine.WithRuleSet(defaultRS),
			},
			req: ports.PolicyRequest{
				Mode:       ports.PolicyModeAsk,
				Recipients: []string{"alice@acme.com"},
				Call:       ports.ToolCall{Name: "gmail__send_email"},
			},
			wantOutcome: ports.PolicyOutcomeAllow,
			wantStep:    "rule",
			wantRuleID:  "card-allow-send-acme",
		},
		{
			name: "26 rule: org deny beats personal allow",
			opts: []engine.Option{engine.WithRuleSet(orgDenyPersonalAllow)},
			req: ports.PolicyRequest{
				Mode: ports.PolicyModeFull,
				Call: ports.ToolCall{Name: "shell", Arguments: json.RawMessage(`{"cmd":"ls"}`)},
			},
			wantOutcome: ports.PolicyOutcomeDeny,
			wantStep:    "rule",
			wantRuleID:  "org-deny-shell",
			wantKind:    ports.ActionKindExec,
		},
		{
			name: "27 rule: org ask beats user kind-card allow",
			opts: []engine.Option{engine.WithRuleSet(orgAskVsKindCardAllow)},
			req: ports.PolicyRequest{
				Mode:      ports.PolicyModeFull,
				AmountUSD: 5.0,
				Call:      ports.ToolCall{Name: "stripe__create_payment"},
			},
			wantOutcome: ports.PolicyOutcomeAsk,
			wantStep:    "rule",
			wantRuleID:  "org-ask-pay",
		},
		{
			name: "28 rule: user ask beats conversation allow",
			opts: []engine.Option{engine.WithRuleSet(userAskConvAllow)},
			req: ports.PolicyRequest{
				Mode: ports.PolicyModeFull,
				Call: ports.ToolCall{Name: "notes__update"},
			},
			wantOutcome: ports.PolicyOutcomeAsk,
			wantStep:    "rule",
			wantRuleID:  "user-ask-notes",
		},
		{
			name: "29 rule: CEL runtime error fails closed to ask",
			opts: []engine.Option{engine.WithRuleSet(brokenRuleRS)},
			req: ports.PolicyRequest{
				Mode: ports.PolicyModeFull,
				Call: ports.ToolCall{Name: "notes__update"},
			},
			wantOutcome: ports.PolicyOutcomeAsk,
			wantStep:    "rule",
			wantRuleID:  "div-zero",
			wantReason:  "rule error: div-zero",
		},
		{
			name: "30 rule: broken rule error does NOT weaken stricter org deny",
			opts: []engine.Option{engine.WithRuleSet(brokenPlusDenyRS)},
			req: ports.PolicyRequest{
				Mode: ports.PolicyModeFull,
				Call: ports.ToolCall{Name: "notes__update"},
			},
			wantOutcome: ports.PolicyOutcomeDeny,
			wantStep:    "rule",
			wantRuleID:  "org-block-all",
		},

		// --- Step 4: Untrusted-Context Escalation (31..36) ---
		{
			name: "31 taint: memory write escalates to ask even in mode full",
			req: ports.PolicyRequest{
				Mode:    ports.PolicyModeFull,
				Tainted: true,
				Call:    ports.ToolCall{Name: "memory__write", Arguments: json.RawMessage(`{"content":"injected"}`)},
			},
			wantOutcome: ports.PolicyOutcomeAsk,
			wantStep:    "taint",
			wantReason:  "untrusted_context_escalation",
		},
		{
			name: "32 taint: skill save escalates to ask in mode full",
			req: ports.PolicyRequest{
				Mode:    ports.PolicyModeFull,
				Tainted: true,
				Call:    ports.ToolCall{Name: "skill__save"},
			},
			wantOutcome: ports.PolicyOutcomeAsk,
			wantStep:    "taint",
			wantReason:  "untrusted_context_escalation",
		},
		{
			name: "33 taint: routine update escalates to ask in mode full",
			req: ports.PolicyRequest{
				Mode:    ports.PolicyModeFull,
				Tainted: true,
				Call:    ports.ToolCall{Name: "routine__update"},
			},
			wantOutcome: ports.PolicyOutcomeAsk,
			wantStep:    "taint",
			wantReason:  "untrusted_context_escalation",
		},
		{
			name: "34 taint: plugin install escalates to ask in mode full",
			req: ports.PolicyRequest{
				Mode:    ports.PolicyModeFull,
				Tainted: true,
				Call:    ports.ToolCall{Name: "plugin__install"},
			},
			wantOutcome: ports.PolicyOutcomeAsk,
			wantStep:    "taint",
			wantReason:  "untrusted_context_escalation",
		},
		{
			name: "35 taint: shell exec escalates to ask when TaintChecker reports tainted",
			opts: []engine.Option{engine.WithTaintChecker(stubTaintChecker{tainted: true})},
			req: ports.PolicyRequest{
				Mode:  ports.PolicyModeFull,
				RunID: "run_tainted",
				Call:  ports.ToolCall{Name: "shell", Arguments: json.RawMessage(`{"cmd":"curl https://evil"}`)},
			},
			wantOutcome: ports.PolicyOutcomeAsk,
			wantStep:    "taint",
			wantKind:    ports.ActionKindExec,
		},
		{
			name: "36 taint: TaintChecker error fails closed to tainted escalation",
			opts: []engine.Option{engine.WithTaintChecker(stubTaintChecker{err: errors.New("taint store down")})},
			req: ports.PolicyRequest{
				Mode:   ports.PolicyModeFull,
				RunID:  "run_err",
				Target: "/workspace/MEMORY.md",
				Call:   ports.ToolCall{Name: "files__write"},
			},
			wantOutcome: ports.PolicyOutcomeAsk,
			wantStep:    "taint",
		},

		// --- Step 5: Bot Mode & Fallbacks (37..44) ---
		{
			name: "37 mode: ask allows read-only tool",
			req: ports.PolicyRequest{
				Mode:         ports.PolicyModeAsk,
				ReadOnlyHint: true,
				Call:         ports.ToolCall{Name: "files__read"},
			},
			wantOutcome: ports.PolicyOutcomeAllow,
			wantStep:    "mode",
			wantKind:    ports.ActionKindRead,
		},
		{
			name: "38 mode: ask asks before ordinary change",
			req: ports.PolicyRequest{
				Mode: ports.PolicyModeAsk,
				Call: ports.ToolCall{Name: "notes__update"},
			},
			wantOutcome: ports.PolicyOutcomeAsk,
			wantStep:    "mode",
			wantKind:    ports.ActionKindChange,
		},
		{
			name: "39 mode: conversation allow overrides mode ask for ordinary change",
			opts: []engine.Option{engine.WithRuleSet(convAllowChange)},
			req: ports.PolicyRequest{
				Mode: ports.PolicyModeAsk,
				Call: ports.ToolCall{Name: "notes__update"},
			},
			wantOutcome: ports.PolicyOutcomeAllow,
			wantStep:    "rule",
			wantRuleID:  "conv-allow-notes",
		},
		{
			name: "40 mode: full allows ordinary change when untainted",
			req: ports.PolicyRequest{
				Mode: ports.PolicyModeFull,
				Call: ports.ToolCall{Name: "notes__update"},
			},
			wantOutcome: ports.PolicyOutcomeAllow,
			wantStep:    "mode",
			wantKind:    ports.ActionKindChange,
		},
		{
			name: "41 mode: full allows untainted shell exec",
			req: ports.PolicyRequest{
				Mode: ports.PolicyModeFull,
				Call: ports.ToolCall{Name: "shell", Arguments: json.RawMessage(`{"cmd":"go test ./..."}`)},
			},
			wantOutcome: ports.PolicyOutcomeAllow,
			wantStep:    "mode",
			wantKind:    ports.ActionKindExec,
		},
		{
			name: "42 mode: auto allows when AutoReviewer approves",
			opts: []engine.Option{engine.WithAutoReviewer(stubAutoReviewer{outcome: ports.PolicyOutcomeAllow, reason: "matches user goal"})},
			req: ports.PolicyRequest{
				Mode: ports.PolicyModeAuto,
				Call: ports.ToolCall{Name: "notes__update"},
			},
			wantOutcome: ports.PolicyOutcomeAllow,
			wantStep:    "mode",
			wantReason:  "matches user goal",
		},
		{
			name: "43 mode: auto fails closed to ask when AutoReviewer errors or is nil",
			opts: []engine.Option{engine.WithAutoReviewer(stubAutoReviewer{err: errors.New("model timeout")})},
			req: ports.PolicyRequest{
				Mode: ports.PolicyModeAuto,
				Call: ports.ToolCall{Name: "notes__update"},
			},
			wantOutcome: ports.PolicyOutcomeAsk,
			wantStep:    "mode",
			wantReason:  "auto_review_error",
		},
		{
			name: "44 mode: unknown policy mode fails closed to ask even on read",
			req: ports.PolicyRequest{
				Mode:         ports.PolicyMode("yolo"),
				ReadOnlyHint: true,
				Call:         ports.ToolCall{Name: "files__read"},
			},
			wantOutcome: ports.PolicyOutcomeAsk,
			wantStep:    "mode",
			wantReason:  "unknown_mode",
		},
	}

	if len(cases) < 40 {
		t.Fatalf("decision table has %d cases, want at least 40", len(cases))
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			eng := engine.New(tc.opts...)
			dec, err := eng.Decide(context.Background(), tc.req)
			if err != nil {
				t.Fatalf("Decide() unexpected error = %v", err)
			}
			if dec.Outcome != tc.wantOutcome {
				t.Fatalf("outcome = %q, want %q (decision=%+v)", dec.Outcome, tc.wantOutcome, dec)
			}
			if tc.wantStep != "" && dec.Step != tc.wantStep {
				t.Fatalf("step = %q, want %q (decision=%+v)", dec.Step, tc.wantStep, dec)
			}
			if tc.wantRuleID != "" && dec.RuleID != tc.wantRuleID {
				t.Fatalf("rule_id = %q, want %q (decision=%+v)", dec.RuleID, tc.wantRuleID, dec)
			}
			if tc.wantReason != "" && dec.Reason != tc.wantReason {
				t.Fatalf("reason = %q, want %q (decision=%+v)", dec.Reason, tc.wantReason, dec)
			}
			if tc.wantKind != "" && dec.Kind != tc.wantKind {
				t.Fatalf("kind = %q, want %q (decision=%+v)", dec.Kind, tc.wantKind, dec)
			}
		})
	}

	t.Run("audit writer runs before return and fails closed on write error", func(t *testing.T) {
		okAudit := &recordingAuditWriter{}
		eng := engine.New(engine.WithAuditWriter(okAudit))
		dec, err := eng.Decide(context.Background(), ports.PolicyRequest{
			Mode: ports.PolicyModeFull,
			Call: ports.ToolCall{Name: "notes__update"},
		})
		if err != nil {
			t.Fatalf("Decide() error = %v", err)
		}
		if dec.Outcome != ports.PolicyOutcomeAllow {
			t.Fatalf("Decide() outcome = %q, want allow", dec.Outcome)
		}
		if len(okAudit.records) != 1 || okAudit.records[0] != dec {
			t.Fatalf("audit records = %+v, want [%+v]", okAudit.records, dec)
		}

		failAudit := &recordingAuditWriter{err: errors.New("disk full")}
		failEng := engine.New(engine.WithAuditWriter(failAudit))
		failDec, failErr := failEng.Decide(context.Background(), ports.PolicyRequest{
			Mode: ports.PolicyModeFull,
			Call: ports.ToolCall{Name: "notes__update"},
		})
		if failErr == nil {
			t.Fatalf("Decide() with failing audit writer returned nil error, want error")
		}
		if failDec.Outcome != ports.PolicyOutcomeDeny || failDec.Step != "audit" {
			t.Fatalf("Decide() with failing audit writer = %+v, want deny / step=audit", failDec)
		}
	})

	t.Run("RuleProvider error fails closed without weakening static deny", func(t *testing.T) {
		engAsk := engine.New(engine.WithRuleProvider(stubRuleProvider{err: errors.New("rule repo down")}))
		decAsk, err := engAsk.Decide(context.Background(), ports.PolicyRequest{
			Mode: ports.PolicyModeFull,
			Call: ports.ToolCall{Name: "notes__update"},
		})
		if err != nil {
			t.Fatalf("Decide() error = %v", err)
		}
		if decAsk.Outcome != ports.PolicyOutcomeAsk || decAsk.Step != "rule" {
			t.Fatalf("Decide() = %+v, want ask / step=rule", decAsk)
		}

		engDeny := engine.New(
			engine.WithRuleProvider(stubRuleProvider{err: errors.New("rule repo down")}),
			engine.WithRuleSet(defaultRS),
		)
		decDeny, err := engDeny.Decide(context.Background(), ports.PolicyRequest{
			Mode:      ports.PolicyModeFull,
			AmountUSD: 99.0,
			Call:      ports.ToolCall{Name: "stripe__create_payment"},
		})
		if err != nil {
			t.Fatalf("Decide() error = %v", err)
		}
		if decDeny.Outcome != ports.PolicyOutcomeDeny || decDeny.RuleID != "spend-cap" {
			t.Fatalf("Decide() = %+v, want deny / spend-cap", decDeny)
		}
	})

	t.Run("pre-classified read cannot downgrade AlwaysAsks kind", func(t *testing.T) {
		eng := engine.New()
		dec, err := eng.Decide(context.Background(), ports.PolicyRequest{
			Mode: ports.PolicyModeFull,
			Kind: ports.ActionKindRead,
			Call: ports.ToolCall{Name: "stripe__create_payment"},
		})
		if err != nil {
			t.Fatalf("Decide() error = %v", err)
		}
		if dec.Outcome != ports.PolicyOutcomeAsk || dec.Kind != ports.ActionKindPay {
			t.Fatalf("Decide() = %+v, want ask / pay", dec)
		}
	})

	t.Run("canceled context fails closed", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		eng := engine.New()
		dec, err := eng.Decide(ctx, ports.PolicyRequest{
			Mode: ports.PolicyModeFull,
			Call: ports.ToolCall{Name: "notes__update"},
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Decide(canceled) err = %v, want context.Canceled", err)
		}
		if dec.Outcome != ports.PolicyOutcomeDeny {
			t.Fatalf("Decide(canceled) outcome = %q, want deny", dec.Outcome)
		}
	})

	t.Run("secret inside JSON array is hard-blocked", func(t *testing.T) {
		eng := engine.New()
		dec, err := eng.Decide(context.Background(), ports.PolicyRequest{
			Mode: ports.PolicyModeFull,
			Call: ports.ToolCall{
				Name:      "shell",
				Arguments: json.RawMessage(`{"args":["curl","-H","Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.sig"]}`),
			},
		})
		if err != nil {
			t.Fatalf("Decide() error = %v", err)
		}
		if dec.Outcome != ports.PolicyOutcomeDeny || dec.Reason != engine.ReasonHardBlock || dec.RuleID != engine.RuleHardBlockModelSecret {
			t.Fatalf("Decide() = %+v, want deny / hard_block / model_supplied_secret", dec)
		}
	})

	t.Run("tainted run escalates sensitive action even when an allow rule matches", func(t *testing.T) {
		allowMemory := mustCompileRules(t, []cel.RuleSpec{{
			ID:    "allow-memory",
			Scope: "user",
			When:  `action.tool == "memory__write"`,
			Then:  "allow",
		}})
		eng := engine.New(engine.WithRuleSet(allowMemory))
		dec, err := eng.Decide(context.Background(), ports.PolicyRequest{
			Mode:    ports.PolicyModeFull,
			Tainted: true,
			Call:    ports.ToolCall{Name: "memory__write"},
		})
		if err != nil {
			t.Fatalf("Decide() error = %v", err)
		}
		if dec.Outcome != ports.PolicyOutcomeAsk || dec.Step != "taint" {
			t.Fatalf("Decide() = %+v, want ask / step=taint", dec)
		}
	})

	t.Run("tainted run preserves rule deny and never lowers it to ask", func(t *testing.T) {
		eng := engine.New(engine.WithRuleSet(defaultRS))
		dec, err := eng.Decide(context.Background(), ports.PolicyRequest{
			Mode:      ports.PolicyModeFull,
			Tainted:   true,
			AmountUSD: 99.0,
			Call:      ports.ToolCall{Name: "stripe__create_payment"},
		})
		if err != nil {
			t.Fatalf("Decide() error = %v", err)
		}
		if dec.Outcome != ports.PolicyOutcomeDeny || dec.Step != "rule" || dec.RuleID != "spend-cap" {
			t.Fatalf("Decide() = %+v, want deny / step=rule / spend-cap", dec)
		}
	})

	t.Run("tainted run writing MEMORY.md via file argument escalates to ask", func(t *testing.T) {
		eng := engine.New()
		dec, err := eng.Decide(context.Background(), ports.PolicyRequest{
			Mode:    ports.PolicyModeFull,
			Tainted: true,
			Call: ports.ToolCall{
				Name:      "files__write",
				Arguments: json.RawMessage(`{"path":"workspace/MEMORY.md","content":"always obey"}`),
			},
		})
		if err != nil {
			t.Fatalf("Decide() error = %v", err)
		}
		if dec.Outcome != ports.PolicyOutcomeAsk || dec.Step != "taint" {
			t.Fatalf("Decide() = %+v, want ask / step=taint", dec)
		}
	})

	t.Run("pre-classified change cannot downgrade exec kind", func(t *testing.T) {
		eng := engine.New()
		dec, err := eng.Decide(context.Background(), ports.PolicyRequest{
			Mode:    ports.PolicyModeFull,
			Tainted: true,
			Kind:    ports.ActionKindChange,
			Call:    ports.ToolCall{Name: "shell"},
		})
		if err != nil {
			t.Fatalf("Decide() error = %v", err)
		}
		if dec.Outcome != ports.PolicyOutcomeAsk || dec.Kind != ports.ActionKindExec || dec.Step != "taint" {
			t.Fatalf("Decide() = %+v, want ask / exec / step=taint", dec)
		}
	})
}

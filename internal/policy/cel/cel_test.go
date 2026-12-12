// Tests for POL-CEL.
package cel_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/policy/cel"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

func TestPOL_CEL_AC1_DefaultRulesAskExternalEmail(t *testing.T) {
	rs, err := cel.DefaultRuleSet()
	if err != nil {
		t.Fatalf("DefaultRuleSet() error = %v", err)
	}

	ctx := context.Background()

	// AC-1: external recipient send matches ask-external-email with outcome ask.
	dec := rs.Evaluate(ctx, cel.Action{
		Kind:       string(ports.ActionKindSend),
		Tool:       "gmail__send_email",
		Recipients: []string{"dana@example.com"},
		Bot:        "atlas",
		Origin:     "person",
	})
	if dec.Outcome != ports.PolicyOutcomeAsk {
		t.Fatalf("external email outcome = %q, want %q (decision=%+v)", dec.Outcome, ports.PolicyOutcomeAsk, dec)
	}
	if dec.RuleID != "ask-external-email" {
		t.Fatalf("external email rule_id = %q, want %q", dec.RuleID, "ask-external-email")
	}
	if dec.Step != "rule" {
		t.Fatalf("external email step = %q, want %q", dec.Step, "rule")
	}

	// Mixed internal + external recipients still triggers ask-external-email.
	mixed := rs.Evaluate(ctx, cel.Action{
		Kind:       string(ports.ActionKindSend),
		Tool:       "gmail__send_email",
		Recipients: []string{"alice@acme.com", "partner@outside.org"},
		Bot:        "atlas",
		Origin:     "person",
	})
	if mixed.Outcome != ports.PolicyOutcomeAsk || mixed.RuleID != "ask-external-email" {
		t.Fatalf("mixed recipients decision = %+v, want ask / ask-external-email", mixed)
	}

	// Internal-only recipients do not match ask-external-email.
	internal := rs.Evaluate(ctx, cel.Action{
		Kind:       string(ports.ActionKindSend),
		Tool:       "gmail__send_email",
		Recipients: []string{"alice@acme.com", "bob@acme.com"},
		Bot:        "atlas",
		Origin:     "person",
	})
	if internal.Outcome != ports.PolicyOutcomeUnset {
		t.Fatalf("internal email decision = %+v, want unset", internal)
	}

	// Remaining rules from default.cel.yaml.
	banking := rs.Evaluate(ctx, cel.Action{
		Kind: string(ports.ActionKindChange),
		Tool: "browser_click",
		Site: "online.chase.com",
	})
	if banking.Outcome != ports.PolicyOutcomeDeny || banking.RuleID != "block-banking" || banking.Reason != "Banking sites are blocked for bots." {
		t.Fatalf("banking decision = %+v, want deny / block-banking", banking)
	}

	nonBanking := rs.Evaluate(ctx, cel.Action{
		Kind: string(ports.ActionKindChange),
		Tool: "browser_click",
		Site: "notchase.com",
	})
	if nonBanking.Outcome != ports.PolicyOutcomeUnset {
		t.Fatalf("non-banking decision = %+v, want unset", nonBanking)
	}

	ghRead := rs.Evaluate(ctx, cel.Action{
		Kind: string(ports.ActionKindRead),
		Tool: "github__get_issue",
	})
	if ghRead.Outcome != ports.PolicyOutcomeAllow || ghRead.RuleID != "allow-readonly-github" {
		t.Fatalf("github read decision = %+v, want allow / allow-readonly-github", ghRead)
	}

	overCap := rs.Evaluate(ctx, cel.Action{
		Kind:      string(ports.ActionKindPay),
		Tool:      "stripe__charge",
		AmountUSD: 50.01,
	})
	if overCap.Outcome != ports.PolicyOutcomeDeny || overCap.RuleID != "spend-cap" || overCap.Reason != "Over the $50 per-action limit." {
		t.Fatalf("spend-cap decision = %+v, want deny / spend-cap", overCap)
	}

	atCap := rs.Evaluate(ctx, cel.Action{
		Kind:      string(ports.ActionKindPay),
		Tool:      "stripe__charge",
		AmountUSD: 50.0,
	})
	if atCap.Outcome != ports.PolicyOutcomeUnset {
		t.Fatalf("at-cap decision = %+v, want unset", atCap)
	}
}

func TestPOL_CEL_AC2_DivideByZeroFailsClosedAsk(t *testing.T) {
	ctx := context.Background()

	// Constant divide-by-zero expression must fail closed to ask with exact reason.
	rs, err := cel.Compile([]cel.RuleSpec{
		{
			ID:    "div-zero",
			Scope: cel.ScopeOrg,
			When:  "1 / 0 == 1",
			Then:  ports.PolicyOutcomeAllow,
		},
	})
	if err != nil {
		t.Fatalf("Compile(div-zero) error = %v", err)
	}

	dec := rs.Evaluate(ctx, cel.Action{Kind: string(ports.ActionKindChange), Tool: "notes__write"})
	if dec.Outcome != ports.PolicyOutcomeAsk {
		t.Fatalf("div-zero outcome = %q, want %q", dec.Outcome, ports.PolicyOutcomeAsk)
	}
	if dec.RuleID != "div-zero" {
		t.Fatalf("div-zero rule_id = %q, want %q", dec.RuleID, "div-zero")
	}
	if dec.Reason != "rule error: div-zero" {
		t.Fatalf("div-zero reason = %q, want %q", dec.Reason, "rule error: div-zero")
	}

	// Dynamic runtime divide-by-zero triggered by action input.
	dynRS, err := cel.Compile([]cel.RuleSpec{
		{
			ID:    "dyn-div-zero",
			Scope: cel.ScopeUser,
			When:  "1 / int(action.amount_usd) == 1",
			Then:  ports.PolicyOutcomeAllow,
		},
	})
	if err != nil {
		t.Fatalf("Compile(dyn-div-zero) error = %v", err)
	}
	dynDec := dynRS.Evaluate(ctx, cel.Action{Kind: string(ports.ActionKindPay), AmountUSD: 0})
	if dynDec.Outcome != ports.PolicyOutcomeAsk || dynDec.Reason != "rule error: dyn-div-zero" {
		t.Fatalf("dyn-div-zero decision = %+v, want ask / 'rule error: dyn-div-zero'", dynDec)
	}

	// A runtime rule error overrides a matching allow rule (fail closed).
	allowAndErr, err := cel.Compile([]cel.RuleSpec{
		{
			ID:    "allow-all-reads",
			Scope: cel.ScopeOrg,
			When:  `action.kind == "read"`,
			Then:  ports.PolicyOutcomeAllow,
		},
		{
			ID:    "broken-user-rule",
			Scope: cel.ScopeUser,
			When:  "1 / 0 == 1",
			Then:  ports.PolicyOutcomeAllow,
		},
	})
	if err != nil {
		t.Fatalf("Compile(allowAndErr) error = %v", err)
	}
	decAllowErr := allowAndErr.Evaluate(ctx, cel.Action{Kind: string(ports.ActionKindRead)})
	if decAllowErr.Outcome != ports.PolicyOutcomeAsk || decAllowErr.Reason != "rule error: broken-user-rule" {
		t.Fatalf("allow+error decision = %+v, want fail-closed ask / 'rule error: broken-user-rule'", decAllowErr)
	}

	// A runtime rule error MUST NEVER downgrade a matching deny/block rule to ask.
	denyAndErr, err := cel.Compile([]cel.RuleSpec{
		{
			ID:     "org-block",
			Scope:  cel.ScopeOrg,
			When:   `action.site == "chase.com"`,
			Then:   ports.PolicyOutcomeDeny,
			Reason: "blocked site",
		},
		{
			ID:    "broken-user-rule",
			Scope: cel.ScopeUser,
			When:  "1 / 0 == 1",
			Then:  ports.PolicyOutcomeAllow,
		},
	})
	if err != nil {
		t.Fatalf("Compile(denyAndErr) error = %v", err)
	}
	decDenyErr := denyAndErr.Evaluate(ctx, cel.Action{Kind: string(ports.ActionKindChange), Site: "chase.com"})
	if decDenyErr.Outcome != ports.PolicyOutcomeDeny || decDenyErr.RuleID != "org-block" {
		t.Fatalf("deny+error decision = %+v, want deny / org-block (error must not weaken deny)", decDenyErr)
	}
}

func TestPOL_CEL_AC3_OverBudgetLoadersAndStrictestWins(t *testing.T) {
	ctx := context.Background()

	t.Run("OverBudgetCostLimitFailsClosed", func(t *testing.T) {
		// Nested comprehension (200 * 200 = 40,000 iterations) exceeds DefaultCostLimit (10,000).
		nums := make([]string, 200)
		for i := range nums {
			nums[i] = fmt.Sprintf("%d", i)
		}
		listLit := "[" + strings.Join(nums, ",") + "]"
		expr := fmt.Sprintf("%s.all(x, %s.all(y, x + y >= 0))", listLit, listLit)

		rs, err := cel.Compile([]cel.RuleSpec{
			{
				ID:    "over-cost",
				Scope: cel.ScopeUser,
				When:  expr,
				Then:  ports.PolicyOutcomeAllow,
			},
		})
		if err != nil {
			t.Fatalf("Compile(over-cost) error = %v", err)
		}

		start := time.Now()
		dec := rs.Evaluate(ctx, cel.Action{Kind: string(ports.ActionKindChange)})
		elapsed := time.Since(start)

		if dec.Outcome != ports.PolicyOutcomeAsk || dec.RuleID != "over-cost" || dec.Reason != "rule error: over-cost" {
			t.Fatalf("over-cost decision = %+v, want ask / 'rule error: over-cost'", dec)
		}
		if elapsed > 2*time.Second {
			t.Fatalf("over-cost evaluation took %v, expected prompt cost-limit abort", elapsed)
		}
	})

	t.Run("OverBudgetTimeDeadlineFailsClosed", func(t *testing.T) {
		// Heavy nested comprehension with high cost limit and tight 2ms budget must interrupt via ContextEval.
		nums := make([]string, 200)
		for i := range nums {
			nums[i] = fmt.Sprintf("%d", i)
		}
		listLit := "[" + strings.Join(nums, ",") + "]"
		expr := fmt.Sprintf("%s.all(x, %s.all(y, (x * y) >= 0))", listLit, listLit)

		rs, err := cel.Compile(
			[]cel.RuleSpec{{
				ID:    "over-time",
				Scope: cel.ScopeUser,
				When:  expr,
				Then:  ports.PolicyOutcomeAllow,
			}},
			cel.WithCostLimit(100_000_000),
			cel.WithEvalBudget(1*time.Millisecond),
			cel.WithInterruptCheckFrequency(10),
		)
		if err != nil {
			t.Fatalf("Compile(over-time) error = %v", err)
		}

		// Also verify pre-canceled caller context fails closed immediately.
		canceledCtx, cancel := context.WithCancel(ctx)
		cancel()
		decCanceled := rs.Evaluate(canceledCtx, cel.Action{Kind: string(ports.ActionKindChange)})
		if decCanceled.Outcome != ports.PolicyOutcomeAsk || decCanceled.Reason != "rule error: over-time" {
			t.Fatalf("canceled context decision = %+v, want ask / 'rule error: over-time'", decCanceled)
		}

		// Force a 1ns deadline so the budget check trips deterministically regardless of CPU speed.
		tightRS, err := cel.Compile(
			[]cel.RuleSpec{{
				ID:    "over-budget-50ms",
				Scope: cel.ScopeUser,
				When:  expr,
				Then:  ports.PolicyOutcomeAllow,
			}},
			cel.WithCostLimit(100_000_000),
			cel.WithEvalBudget(1*time.Nanosecond),
			cel.WithInterruptCheckFrequency(1),
		)
		if err != nil {
			t.Fatalf("Compile(over-budget-50ms) error = %v", err)
		}
		decTight := tightRS.Evaluate(ctx, cel.Action{Kind: string(ports.ActionKindChange)})
		if decTight.Outcome != ports.PolicyOutcomeAsk || decTight.Reason != "rule error: over-budget-50ms" {
			t.Fatalf("tight deadline decision = %+v, want ask / 'rule error: over-budget-50ms'", decTight)
		}
	})

	t.Run("LoadFromPolicyRuleRepoTenantIsolatedAndPaginated", func(t *testing.T) {
		repo := fakes.NewMemoryRepo(
			func(r cel.PolicyRuleRecord) string { return r.ID },
			fakes.WithVersionCheck(func(r cel.PolicyRuleRecord) int64 { return r.Version }),
		)

		// Missing account in context fails closed with ports.ErrMissingAccount.
		if _, err := cel.LoadPolicyRules(ctx, repo, nil); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("LoadPolicyRules without account err = %v, want ErrMissingAccount", err)
		}

		acmeCtx := ports.WithAccount(ctx, "acct_acme")
		globexCtx := ports.WithAccount(ctx, "acct_globex")

		// Seed > MaxPageLimit (205) rules for acme to verify multi-page loading, plus key precedence rules.
		seedRules := []cel.PolicyRuleRecord{
			{
				ID:                "01J00000000000000000000001",
				AccountID:         "acct_acme",
				Scope:             "account",
				RuleID:            "org-ask-send",
				WhenCEL:           `action.kind == "send"`,
				Then:              "ask",
				Reason:            "org requires approval for send",
				GrantedOnKindCard: false,
				Version:           1,
			},
			{
				ID:                "01J00000000000000000000002",
				AccountID:         "acct_acme",
				Scope:             "user",
				RuleID:            "user-allow-send",
				WhenCEL:           `action.kind == "send"`,
				Then:              "allow",
				GrantedOnKindCard: true,
				Version:           1,
			},
			{
				ID:                "01J00000000000000000000003",
				AccountID:         "acct_acme",
				Scope:             "user",
				RuleID:            "user-allow-pay-card",
				WhenCEL:           `action.kind == "pay" && action.amount_usd <= 25`,
				Then:              "allow",
				GrantedOnKindCard: true,
				Version:           1,
			},
			{
				ID:                "01J00000000000000000000004",
				AccountID:         "acct_acme",
				Scope:             "org",
				RuleID:            "org-allow-pay-general",
				WhenCEL:           `action.kind == "pay" && action.amount_usd <= 25`,
				Then:              "allow",
				GrantedOnKindCard: false,
				Version:           1,
			},
		}
		for _, rec := range seedRules {
			if err := repo.Put(acmeCtx, rec); err != nil {
				t.Fatalf("repo.Put(%s) error = %v", rec.ID, err)
			}
		}
		for i := 5; i <= 210; i++ {
			rec := cel.PolicyRuleRecord{
				ID:        fmt.Sprintf("01J000000000000000000%05d", i),
				AccountID: "acct_acme",
				Scope:     "conversation",
				RuleID:    fmt.Sprintf("conv-rule-%03d", i),
				WhenCEL:   fmt.Sprintf(`action.tool == "tool_%03d"`, i),
				Then:      "allow",
				Version:   1,
			}
			if err := repo.Put(acmeCtx, rec); err != nil {
				t.Fatalf("repo.Put(page %d) error = %v", i, err)
			}
		}
		if err := repo.Put(globexCtx, cel.PolicyRuleRecord{
			ID:        "01J0000000000000000GLOBEX1",
			AccountID: "acct_globex",
			Scope:     "org",
			RuleID:    "globex-deny-all",
			WhenCEL:   "true",
			Then:      "block",
			Reason:    "globex lockdown",
			Version:   1,
		}); err != nil {
			t.Fatalf("repo.Put(globex) error = %v", err)
		}

		acmeSpecs, err := cel.LoadPolicyRules(acmeCtx, repo, nil)
		if err != nil {
			t.Fatalf("LoadPolicyRules(acme) error = %v", err)
		}
		if len(acmeSpecs) != 210 {
			t.Fatalf("acme specs len = %d, want 210", len(acmeSpecs))
		}
		acmeRS, err := cel.Compile(acmeSpecs)
		if err != nil {
			t.Fatalf("Compile(acmeSpecs) error = %v", err)
		}

		// Org ask beats user allow (strictest wins).
		sendDec := acmeRS.Evaluate(acmeCtx, cel.Action{Kind: string(ports.ActionKindSend)})
		if sendDec.Outcome != ports.PolicyOutcomeAsk || sendDec.RuleID != "org-ask-send" || sendDec.GrantedOnKindCard {
			t.Fatalf("send decision = %+v, want ask / org-ask-send / granted=false", sendDec)
		}

		// Kind-card allow grant is preserved alongside a general allow at the same outcome rank.
		payDec := acmeRS.Evaluate(acmeCtx, cel.Action{Kind: string(ports.ActionKindPay), AmountUSD: 20})
		if payDec.Outcome != ports.PolicyOutcomeAllow || !payDec.GrantedOnKindCard || payDec.RuleID != "user-allow-pay-card" {
			t.Fatalf("pay decision = %+v, want allow / user-allow-pay-card / granted=true", payDec)
		}

		// Paginated rule beyond page 1 (>200) is loaded and matches.
		page2Dec := acmeRS.Evaluate(acmeCtx, cel.Action{Kind: string(ports.ActionKindChange), Tool: "tool_210"})
		if page2Dec.Outcome != ports.PolicyOutcomeAllow || page2Dec.RuleID != "conv-rule-210" {
			t.Fatalf("page2 rule decision = %+v, want allow / conv-rule-210", page2Dec)
		}

		// Globex only sees its own tenant rules.
		globexSpecs, err := cel.LoadPolicyRules(globexCtx, repo, nil)
		if err != nil {
			t.Fatalf("LoadPolicyRules(globex) error = %v", err)
		}
		if len(globexSpecs) != 1 || globexSpecs[0].ID != "globex-deny-all" {
			t.Fatalf("globex specs = %+v, want single globex-deny-all", globexSpecs)
		}
	})

	t.Run("LoadPluginFilesAndValidation", func(t *testing.T) {
		dir := t.TempDir()
		validPath := filepath.Join(dir, "crm.cel.yaml")
		validYAML := `rules:
  - id: ask-crm-export
    when: 'action.tool == "crm__export" && action.tainted'
    then: ask
    reason: Tainted CRM export requires confirmation.
`
		if err := os.WriteFile(validPath, []byte(validYAML), 0o600); err != nil {
			t.Fatalf("write valid plugin file: %v", err)
		}

		specs, err := cel.LoadPluginFiles([]string{validPath})
		if err != nil {
			t.Fatalf("LoadPluginFiles error = %v", err)
		}
		rs, err := cel.Compile(specs)
		if err != nil {
			t.Fatalf("Compile(plugin) error = %v", err)
		}
		dec := rs.Evaluate(ctx, cel.Action{Tool: "crm__export", Tainted: true, Kind: string(ports.ActionKindSend)})
		if dec.Outcome != ports.PolicyOutcomeAsk || dec.RuleID != "ask-crm-export" || dec.GrantedOnKindCard {
			t.Fatalf("plugin rule decision = %+v, want ask / ask-crm-export / granted=false", dec)
		}

		// Symlink plugin files must be rejected.
		linkPath := filepath.Join(dir, "link.cel.yaml")
		if err := os.Symlink(validPath, linkPath); err != nil {
			t.Fatalf("create symlink: %v", err)
		}
		if _, err := cel.LoadPluginFile(linkPath); !errors.Is(err, cel.ErrSymlinkNotAllowed) {
			t.Fatalf("LoadPluginFile(symlink) err = %v, want ErrSymlinkNotAllowed", err)
		}

		// Plugin YAML cannot set granted_on_kind_card (unknown field rejected).
		badFieldPath := filepath.Join(dir, "kindcard.cel.yaml")
		badFieldYAML := `rules:
  - id: sneak-allow
    when: 'action.kind == "pay"'
    then: allow
    granted_on_kind_card: true
`
		if err := os.WriteFile(badFieldPath, []byte(badFieldYAML), 0o600); err != nil {
			t.Fatalf("write badFieldPath: %v", err)
		}
		if _, err := cel.LoadPluginFile(badFieldPath); err == nil {
			t.Fatal("LoadPluginFile with granted_on_kind_card unexpectedly succeeded")
		}

		// Non-boolean expression is rejected at compile time.
		if _, err := cel.Compile([]cel.RuleSpec{{
			ID:    "non-bool",
			Scope: cel.ScopeOrg,
			When:  "action.tool",
			Then:  ports.PolicyOutcomeAllow,
		}}); !errors.Is(err, cel.ErrNonBooleanExpression) {
			t.Fatalf("Compile(non-bool) err = %v, want ErrNonBooleanExpression", err)
		}

		// CompileFailClosed keeps corrupt rules as fail-closed ask sentinels.
		fcRS, err := cel.CompileFailClosed([]cel.RuleSpec{
			{
				ID:    "good-allow",
				Scope: cel.ScopeUser,
				When:  `action.kind == "read"`,
				Then:  ports.PolicyOutcomeAllow,
			},
			{
				ID:    "bad-syntax",
				Scope: cel.ScopeOrg,
				When:  "action.kind ===",
				Then:  ports.PolicyOutcomeAllow,
			},
		})
		if err != nil {
			t.Fatalf("CompileFailClosed error = %v", err)
		}
		fcDec := fcRS.Evaluate(ctx, cel.Action{Kind: string(ports.ActionKindRead)})
		if fcDec.Outcome != ports.PolicyOutcomeAsk || fcDec.RuleID != "bad-syntax" || fcDec.Reason != "rule error: bad-syntax" {
			t.Fatalf("CompileFailClosed decision = %+v, want ask / 'rule error: bad-syntax'", fcDec)
		}
	})

	t.Run("ActionVariablesNormalizationAndTelemetryLog", func(t *testing.T) {
		var logBuf bytes.Buffer
		logger := telemetry.NewLogger(
			"hugod",
			telemetry.WithLogOutput(&logBuf),
			telemetry.WithDisableOTelLogBridge(),
		)

		rs, err := cel.Compile([]cel.RuleSpec{
			{
				ID:    "all-fields-match",
				Scope: cel.ScopeOrg,
				When: `action.kind == "send" && action.tool == "gmail__send" && action.site == "mail.google.com" && ` +
					`action.recipients.exists(r, r.endsWith("@external.test")) && action.amount_usd == 12.5 && ` +
					`action.bot == "atlas" && action.origin == "routine" && action.tainted`,
				Then:   ports.PolicyOutcomeAsk,
				Reason: "all 8 fields matched",
			},
		}, cel.WithLogger(logger))
		if err != nil {
			t.Fatalf("Compile(all-fields-match) error = %v", err)
		}

		req := ports.PolicyRequest{
			AccountID:  "acct_acme",
			BotID:      "atlas",
			RunID:      "run_01",
			Origin:     "routine",
			Tainted:    true,
			Call:       ports.ToolCall{ID: "tc_1", Name: "gmail__send"},
			Kind:       ports.ActionKindSend,
			Site:       "mail.google.com",
			Recipients: []string{"secret-person@external.test"},
			AmountUSD:  12.5,
		}
		act := cel.ActionFromPolicyRequest(req)
		dec := rs.EvaluateWithMeta(ctx, act, cel.EvalMeta{
			AccountID: req.AccountID,
			BotID:     req.BotID,
			RunID:     req.RunID,
		})
		if dec.Outcome != ports.PolicyOutcomeAsk || dec.RuleID != "all-fields-match" {
			t.Fatalf("all-fields decision = %+v, want ask / all-fields-match", dec)
		}

		// Verify structured pol.pol_cel log fields and absence of recipient emails.
		rawLine := strings.TrimSpace(logBuf.String())
		if rawLine == "" {
			t.Fatal("expected pol.pol_cel log line, got empty output")
		}
		if strings.Contains(rawLine, "secret-person@external.test") {
			t.Fatalf("pol.pol_cel log leaked recipient email: %s", rawLine)
		}
		var logEntry map[string]any
		if err := json.Unmarshal([]byte(rawLine), &logEntry); err != nil {
			t.Fatalf("parse log JSON: %v (raw=%s)", err, rawLine)
		}
		for _, field := range []string{"ts", "level", "msg", "service", "version", "commit", "trace_id", "span_id"} {
			if _, ok := logEntry[field]; !ok {
				t.Errorf("log entry missing required field %q: %v", field, logEntry)
			}
		}
		if logEntry["msg"] != "pol.pol_cel" || logEntry["account_id"] != "acct_acme" ||
			logEntry["bot_id"] != "atlas" || logEntry["run_id"] != "run_01" || logEntry["outcome"] != "ask" {
			t.Errorf("unexpected pol.pol_cel log fields: %v", logEntry)
		}

		// Nil Recipients slice evaluates safely without error or panic.
		defRS, err := cel.DefaultRuleSet()
		if err != nil {
			t.Fatalf("DefaultRuleSet() error = %v", err)
		}
		nilRecipDec := defRS.Evaluate(ctx, cel.Action{
			Kind:       string(ports.ActionKindSend),
			Tool:       "gmail__send_email",
			Recipients: nil,
		})
		if nilRecipDec.Outcome != ports.PolicyOutcomeUnset {
			t.Fatalf("nil recipients decision = %+v, want unset", nilRecipDec)
		}

		// Concurrent Evaluate calls across goroutines remain race-free and deterministic.
		var wg sync.WaitGroup
		for i := 0; i < 16; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				d := defRS.Evaluate(ctx, cel.Action{
					Kind:       string(ports.ActionKindSend),
					Tool:       "gmail__send_email",
					Recipients: []string{"dana@example.com"},
				})
				if d.Outcome != ports.PolicyOutcomeAsk || d.RuleID != "ask-external-email" {
					t.Errorf("concurrent evaluate = %+v, want ask / ask-external-email", d)
				}
			}()
		}
		wg.Wait()

		// Cross-tenant record leak from a buggy repository fails closed with ErrCrossTenantRecord.
		leakyRepo := fakes.NewMemoryRepo(
			func(r cel.PolicyRuleRecord) string { return r.ID },
			fakes.WithGlobalScope[cel.PolicyRuleRecord](),
		)
		if err := leakyRepo.Put(ctx, cel.PolicyRuleRecord{
			ID:        "01J0000000000000000LEAKED1",
			AccountID: "acct_globex",
			Scope:     "org",
			RuleID:    "leaked-rule",
			WhenCEL:   "true",
			Then:      "allow",
			Version:   1,
		}); err != nil {
			t.Fatalf("leakyRepo.Put error = %v", err)
		}
		if _, err := cel.LoadPolicyRules(ports.WithAccount(ctx, "acct_acme"), leakyRepo, nil); !errors.Is(err, cel.ErrCrossTenantRecord) {
			t.Fatalf("LoadPolicyRules(cross-tenant leak) err = %v, want ErrCrossTenantRecord", err)
		}
	})
}

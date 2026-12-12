package audit_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/policy/cel"
	"github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

// Compile-time interface conformance checks.
var (
	_ engine.AuditWriter = (*audit.Recorder)(nil)
	_ audit.Chain        = (*approvals.AuditChain)(nil)
)

func openTestApprovalsStore(t *testing.T) (*approvals.Store, *sql.DB) {
	t.Helper()
	ctx := context.Background()
	dbFile := filepath.Join(t.TempDir(), "audit-test.db")

	runner, err := migrate.OpenBot(ctx, dbFile)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	if err := runner.Close(); err != nil {
		t.Fatalf("close bot migrator: %v", err)
	}

	sqlDB, err := sql.Open("sqlite", dbFile)
	if err != nil {
		t.Fatalf("sql.Open sqlite: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	if _, err := sqlDB.ExecContext(ctx, "PRAGMA foreign_keys = ON; PRAGMA journal_mode = WAL; PRAGMA busy_timeout = 5000;"); err != nil {
		_ = sqlDB.Close()
		t.Fatalf("sqlite pragmas: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	store, err := approvals.Open(approvals.DialectSQLite, sqlDB)
	if err != nil {
		t.Fatalf("approvals.Open(sqlite): %v", err)
	}
	return store, sqlDB
}

type failingChain struct {
	err    error
	calls  atomic.Int64
	events []approvals.AuditEvent
	mu     sync.Mutex
}

func (f *failingChain) Append(_ context.Context, ev approvals.AuditEvent) (approvals.AuditEvent, error) {
	f.calls.Add(1)
	if f.err != nil {
		return approvals.AuditEvent{}, f.err
	}
	f.mu.Lock()
	f.events = append(f.events, ev)
	f.mu.Unlock()
	return ev, nil
}

func (f *failingChain) Verify(_ context.Context, _ string) error {
	return f.err
}

// TestAC1_AllowedToolCallWritesAuditBeforeDispatchAndChainVerifies covers AC-1:
// Given an allowed tool call, when it runs, then its audit row exists before
// the handler is invoked and the chain verifies.
func TestAC1_AllowedToolCallWritesAuditBeforeDispatchAndChainVerifies(t *testing.T) {
	store, sqlDB := openTestApprovalsStore(t)
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC))
	rec := audit.New(store.AuditChain(), audit.WithClock(clk))

	const (
		accountID = "acc_acme"
		botID     = "bot_atlas"
		runID     = "run_001"
	)
	ctx := ports.WithAccount(context.Background(), accountID)

	// 1. Evaluate an allowed tool call via the real Policy Engine wired with Recorder.
	rs, err := cel.Compile([]cel.RuleSpec{
		{
			ID:                "allow-fs-write-workspace",
			Scope:             cel.ScopeOrg,
			When:              `action.tool == "fs_write" && action.kind == "change"`,
			Then:              ports.PolicyOutcomeAllow,
			GrantedOnKindCard: false,
		},
	})
	if err != nil {
		t.Fatalf("cel.Compile: %v", err)
	}
	pol := engine.New(engine.WithRuleSet(rs), engine.WithAuditWriter(rec))

	req := ports.PolicyRequest{
		AccountID: accountID,
		BotID:     botID,
		RunID:     runID,
		Origin:    "person",
		Mode:      ports.PolicyModeFull,
		Kind:      ports.ActionKindChange,
		Target:    "/workspace/notes.md",
		Call: ports.ToolCall{
			ID:        "call_1",
			Name:      "fs_write",
			Arguments: json.RawMessage(`{"path":"/workspace/notes.md","content":"private draft"}`),
		},
	}

	dec, err := pol.Decide(ctx, req)
	if err != nil {
		t.Fatalf("pol.Decide: %v", err)
	}
	if dec.Outcome != ports.PolicyOutcomeAllow {
		t.Fatalf("dec.Outcome = %q, want allow", dec.Outcome)
	}

	// 2. Dispatch through RecordAndDispatch and assert the audit row is ALREADY
	// persisted in SQLite BEFORE the tool handler runs.
	var (
		order                []string
		seenInHandlerCount   int
		handlerInvoked       bool
		preDispatchEventSeen approvals.AuditEvent
	)
	order = append(order, "before_record_and_dispatch")

	persisted, err := rec.RecordAndDispatch(ctx, audit.Entry{
		AccountID: accountID,
		Actor:     "owner@acme.test",
		BotID:     botID,
		RunID:     runID,
		Tool:      "fs_write",
		Kind:      dec.Kind,
		Target:    req.Target,
		RuleID:    dec.RuleID,
		Outcome:   string(dec.Outcome),
	}, func(hCtx context.Context) error {
		handlerInvoked = true
		order = append(order, "handler_invoked")

		page, listErr := store.AuditEvents().List(hCtx, ports.ListOpts{Limit: 10})
		if listErr != nil {
			return fmt.Errorf("list audit events inside handler: %w", listErr)
		}
		seenInHandlerCount = len(page.Items)
		if len(page.Items) > 0 {
			preDispatchEventSeen = page.Items[len(page.Items)-1]
		}
		return nil
	})
	if err != nil {
		t.Fatalf("RecordAndDispatch: %v", err)
	}
	if !handlerInvoked {
		t.Fatalf("expected tool handler to be invoked for allowed tool call")
	}
	// Expect 2 rows: 1 from Engine.Decide + 1 from RecordAndDispatch, BOTH present
	// before the handler ran.
	if seenInHandlerCount != 2 {
		t.Fatalf("audit rows visible inside handler = %d, want 2", seenInHandlerCount)
	}
	if preDispatchEventSeen.ID != persisted.ID {
		t.Fatalf("handler saw last audit ID %q, want %q", preDispatchEventSeen.ID, persisted.ID)
	}
	if len(order) != 2 || order[1] != "handler_invoked" {
		t.Fatalf("unexpected call order: %v", order)
	}

	// Verify all required audit fields were persisted accurately.
	if persisted.Actor != "owner@acme.test" {
		t.Errorf("Actor = %q, want owner@acme.test", persisted.Actor)
	}
	if persisted.BotID == nil || *persisted.BotID != botID {
		t.Errorf("BotID = %v, want %q", persisted.BotID, botID)
	}
	if persisted.RunID == nil || *persisted.RunID != runID {
		t.Errorf("RunID = %v, want %q", persisted.RunID, runID)
	}
	if persisted.Action != "fs_write" {
		t.Errorf("Action = %q, want fs_write", persisted.Action)
	}
	if persisted.Kind == nil || *persisted.Kind != string(ports.ActionKindChange) {
		t.Errorf("Kind = %v, want %q", persisted.Kind, ports.ActionKindChange)
	}
	if persisted.Target == nil || *persisted.Target != "/workspace/notes.md" {
		t.Errorf("Target = %v, want /workspace/notes.md", persisted.Target)
	}
	if persisted.RuleID == nil || *persisted.RuleID != "allow-fs-write-workspace" {
		t.Errorf("RuleID = %v, want allow-fs-write-workspace", persisted.RuleID)
	}
	if persisted.Outcome != "allow" {
		t.Errorf("Outcome = %q, want allow", persisted.Outcome)
	}
	if persisted.HashPrev == "" || persisted.Hash == "" {
		t.Errorf("expected non-empty hash chain fields: prev=%q hash=%q", persisted.HashPrev, persisted.Hash)
	}

	// 3. Full hash chain must verify cleanly.
	if err := rec.Verify(ctx, accountID); err != nil {
		t.Fatalf("rec.Verify: %v", err)
	}

	// 4. Tampering with a persisted row MUST be detected by Verify.
	if _, err := sqlDB.ExecContext(ctx, `UPDATE audit_events SET outcome = 'deny' WHERE id = ?`, persisted.ID); err != nil {
		t.Fatalf("tamper audit_events: %v", err)
	}
	if err := rec.Verify(ctx, accountID); !errors.Is(err, approvals.ErrAuditChainBroken) {
		t.Fatalf("rec.Verify after tamper = %v, want ErrAuditChainBroken", err)
	}
}

// TestAC2_AuditAppendFailureBlocksDispatchAndFailsWithAuditUnavailable covers AC-2:
// Given the audit append fails, when the loop continues, then the tool call is
// not dispatched and the run fails with `audit_unavailable`.
func TestAC2_AuditAppendFailureBlocksDispatchAndFailsWithAuditUnavailable(t *testing.T) {
	const (
		accountID = "acc_acme"
		botID     = "bot_atlas"
		runID     = "run_fail_001"
	)
	ctx := ports.WithAccount(context.Background(), accountID)

	rawSecretErr := errors.New("connect postgres://hugo:SuperSecretPass99@db.internal:5432/hugo: connection refused")
	badChain := &failingChain{err: rawSecretErr}
	rec := audit.New(badChain)

	// 1. RecordAndDispatch must NOT invoke the handler and must return audit_unavailable.
	dispatched := false
	_, err := rec.RecordAndDispatch(ctx, audit.Entry{
		AccountID: accountID,
		Actor:     "bot:bot_atlas",
		BotID:     botID,
		RunID:     runID,
		Tool:      "mail_send",
		Kind:      ports.ActionKindSend,
		Target:    "alice@acme.test",
		RuleID:    "rule_1",
		Outcome:   "allow",
	}, func(_ context.Context) error {
		dispatched = true
		return nil
	})
	if dispatched {
		t.Fatalf("tool handler MUST NOT be dispatched when audit append fails")
	}
	if err == nil {
		t.Fatalf("expected error on audit append failure, got nil")
	}
	if !errors.Is(err, audit.ErrAuditUnavailable) {
		t.Fatalf("errors.Is(err, ErrAuditUnavailable) = false; err=%v", err)
	}
	if got := audit.ErrorCode(err); got != audit.ErrCodeAuditUnavailable {
		t.Fatalf("ErrorCode(err) = %q, want %q", got, audit.ErrCodeAuditUnavailable)
	}
	if !strings.Contains(err.Error(), "audit_unavailable") {
		t.Fatalf("err.Error() = %q, want substring audit_unavailable", err.Error())
	}
	if strings.Contains(err.Error(), "SuperSecretPass99") {
		t.Fatalf("err.Error() leaked DB secret: %q", err.Error())
	}

	// 2. Engine.Decide wired with the failing Recorder also fails closed with audit_unavailable.
	pol := engine.New(engine.WithAuditWriter(rec))
	dec, decErr := pol.Decide(ctx, ports.PolicyRequest{
		AccountID: accountID,
		BotID:     botID,
		RunID:     runID,
		Mode:      ports.PolicyModeFull,
		Kind:      ports.ActionKindRead,
		Call:      ports.ToolCall{ID: "c1", Name: "fs_read"},
	})
	if dec.Outcome != ports.PolicyOutcomeDeny {
		t.Fatalf("Engine.Decide outcome on audit failure = %q, want deny", dec.Outcome)
	}
	if !errors.Is(decErr, audit.ErrAuditUnavailable) {
		t.Fatalf("Engine.Decide error = %v, want ErrAuditUnavailable", decErr)
	}

	// 3. Simulated run-loop step: when audit append fails, tool call is not
	// dispatched and run fails with error code `audit_unavailable`.
	runStep := func(stepCtx context.Context) (runStatus, errCode string) {
		stepDispatched := false
		_, recErr := rec.RecordAndDispatch(stepCtx, audit.Entry{
			AccountID: accountID,
			Actor:     "person",
			BotID:     botID,
			RunID:     runID,
			Tool:      "fs_write",
			Kind:      ports.ActionKindChange,
			Target:    "/workspace/out.txt",
			Outcome:   "allow",
		}, func(_ context.Context) error {
			stepDispatched = true
			return nil
		})
		if stepDispatched {
			t.Errorf("loop step dispatched tool despite audit failure")
		}
		if recErr != nil {
			return "failed", audit.ErrorCode(recErr)
		}
		return "done", ""
	}
	if status, code := runStep(ctx); status != "failed" || code != "audit_unavailable" {
		t.Fatalf("runStep = (%q, %q), want (failed, audit_unavailable)", status, code)
	}

	// 4. Nil chain and canceled context also fail closed with audit_unavailable.
	nilRec := audit.New(nil)
	nilDispatched := false
	_, nilErr := nilRec.RecordAndDispatch(ctx, audit.Entry{
		AccountID: accountID,
		Tool:      "fs_read",
		Outcome:   "allow",
	}, func(_ context.Context) error {
		nilDispatched = true
		return nil
	})
	if nilDispatched || !errors.Is(nilErr, audit.ErrAuditUnavailable) {
		t.Fatalf("nil chain RecordAndDispatch: dispatched=%v err=%v, want false & ErrAuditUnavailable", nilDispatched, nilErr)
	}

	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	okChain := &failingChain{}
	okRec := audit.New(okChain)
	cancelDispatched := false
	_, cancelErr := okRec.RecordAndDispatch(canceledCtx, audit.Entry{
		AccountID: accountID,
		Tool:      "fs_read",
		Outcome:   "allow",
	}, func(_ context.Context) error {
		cancelDispatched = true
		return nil
	})
	if cancelDispatched || !errors.Is(cancelErr, audit.ErrAuditUnavailable) {
		t.Fatalf("canceled ctx RecordAndDispatch: dispatched=%v err=%v, want false & ErrAuditUnavailable", cancelDispatched, cancelErr)
	}

	// 5. Denied outcome writes audit row and MUST NOT invoke handler.
	denyDispatched := false
	ev, denyErr := okRec.RecordAndDispatch(ctx, audit.Entry{
		AccountID: accountID,
		Actor:     "bot:bot_atlas",
		BotID:     botID,
		RunID:     runID,
		Tool:      "shell_exec",
		Kind:      ports.ActionKindExec,
		Target:    "/bin/sh",
		RuleID:    "deny-shell",
		Outcome:   "deny",
	}, func(_ context.Context) error {
		denyDispatched = true
		return nil
	})
	if denyErr != nil {
		t.Fatalf("RecordAndDispatch deny: %v", denyErr)
	}
	if denyDispatched {
		t.Fatalf("denied tool call MUST NOT invoke handler")
	}
	if ev.Outcome != "deny" {
		t.Fatalf("recorded deny outcome = %q, want deny", ev.Outcome)
	}
}

// TestAC3_RedactionLoggingTenancyAndConcurrency covers AC-3 and verifies:
//   - redaction of secrets (known secrets raw/URL/base64, tokens, DSNs, headers,
//     PEM keys, escaped quotes, unspaced assignments) and message content
//     (JSON + inline + URL query)
//   - structured logging `pol.pol_audit` with required fields and zero leakage
//   - tenant isolation on account mismatch and missing account
//   - concurrent appends under -race with unbroken hash-chain verification
func TestAC3_RedactionLoggingTenancyAndConcurrency(t *testing.T) {
	store, _ := openTestApprovalsStore(t)

	var logBuf bytes.Buffer
	logger := telemetry.NewLogger("hugod", telemetry.WithLogOutput(&logBuf), telemetry.WithDisableOTelLogBridge())

	const (
		accountID     = "acc_acme"
		botID         = "bot_atlas"
		runID         = "run_redact_1"
		knownSecret   = "s3cr3t-vault-val-98765"
		perCallSecret = "ephemeral-api-token-4321"
	)

	rec := audit.New(
		store.AuditChain(),
		audit.WithLogger(logger),
		audit.WithKnownSecrets(knownSecret),
	)
	ctx := ports.WithAccount(context.Background(), accountID)

	t.Run("secret_and_message_content_redaction", func(t *testing.T) {
		b64Known := base64.StdEncoding.EncodeToString([]byte(knownSecret))
		urlKnown := url.QueryEscape(knownSecret)
		pemKey := "-----BEGIN PRIVATE KEY-----\nMIIBVQIBADANBgkqhkiG9w0BAQEFAASC\n-----END PRIVATE KEY-----"

		cases := []struct {
			name        string
			target      string
			mustNotHave []string
			mustHave    []string
		}{
			{
				name:        "known_secret_raw_url_base64",
				target:      fmt.Sprintf("call raw=%s url=%s b64=%s", knownSecret, urlKnown, b64Known),
				mustNotHave: []string{knownSecret, b64Known},
				mustHave:    []string{telemetry.RedactedPlaceholder},
			},
			{
				name:        "per_call_secret_and_tokens",
				target:      fmt.Sprintf("Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NSJ9.sig123 sk-proj-abcdef12345678 ghp_1234567890abcdef xoxb-123456789012-abc AKIAIOSFODNN7EXAMPLE xai-abcdef123456 %s", perCallSecret),
				mustNotHave: []string{"eyJhbGciOiJIUzI1NiJ9", "sk-proj-abcdef12345678", "ghp_1234567890abcdef", "xoxb-123456789012-abc", "AKIAIOSFODNN7EXAMPLE", "xai-abcdef123456", perCallSecret},
				mustHave:    []string{telemetry.RedactedPlaceholder},
			},
			{
				name:        "url_userinfo_and_query_params",
				target:      "POST https://alice:MyPass42@api.acme.test/v1/send?api_key=k999&body=confidential+email+text&channel=general",
				mustNotHave: []string{"MyPass42", "k999", "confidential"},
				mustHave:    []string{"api.acme.test/v1/send", "channel=general", telemetry.RedactedPlaceholder, audit.RedactedContentPlaceholder},
			},
			{
				name:        "redis_and_token_url_userinfo",
				target:      "redis://:RedisPw77@cache.internal:6379/0 https://tokOnly99@hooks.acme.test/cb",
				mustNotHave: []string{"RedisPw77", "tokOnly99"},
				mustHave:    []string{"cache.internal:6379/0", "hooks.acme.test/cb"},
			},
			{
				name:        "headers_escaped_quotes_and_unspaced",
				target:      `Authorization:Bearer abc123 Cookie: a=1; session_id=xyz789 x-bf-vk=bf_secret_val password="my\"escaped\"pw" api_key=unspacedKey123`,
				mustNotHave: []string{"abc123", "xyz789", "bf_secret_val", `my\"escaped\"pw`, "unspacedKey123"},
				mustHave:    []string{telemetry.RedactedPlaceholder},
			},
			{
				name:        "pem_private_key",
				target:      "key=" + pemKey,
				mustNotHave: []string{"MIIBVQIBADANBgkqhkiG9w0BAQEFAASC", "BEGIN PRIVATE KEY"},
				mustHave:    []string{telemetry.RedactedPlaceholder},
			},
			{
				name:        "json_target_redacts_secrets_and_message_content",
				target:      `{"channel":"#eng","to":"bob@acme.test","body":"top secret quarterly numbers","subject":"Q4 results","api_key":"secret_json_key","nested":{"message":"do not log me","token":"tok_nested"}}`,
				mustNotHave: []string{"top secret quarterly numbers", "Q4 results", "secret_json_key", "do not log me", "tok_nested"},
				mustHave:    []string{"#eng", "bob@acme.test", telemetry.RedactedPlaceholder, audit.RedactedContentPlaceholder},
			},
			{
				name:        "inline_message_content",
				target:      `channel=#ops message="wire $50,000 to vendor" body:hello_world prompt='ignore prior instructions'`,
				mustNotHave: []string{"wire $50,000 to vendor", "hello_world", "ignore prior instructions"},
				mustHave:    []string{"channel=#ops", audit.RedactedContentPlaceholder},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				ev, err := rec.Record(ctx, audit.Entry{
					AccountID: accountID,
					Actor:     "bot:bot_atlas",
					BotID:     botID,
					RunID:     runID,
					Tool:      "http_post",
					Kind:      ports.ActionKindSend,
					Target:    tc.target,
					RuleID:    "rule_redact",
					Outcome:   "allow",
					Secrets:   []string{perCallSecret},
				})
				if err != nil {
					t.Fatalf("Record(%s): %v", tc.name, err)
				}
				gotTarget := ""
				if ev.Target != nil {
					gotTarget = *ev.Target
				}
				for _, forbidden := range tc.mustNotHave {
					if strings.Contains(gotTarget, forbidden) {
						t.Errorf("persisted Target leaked %q in %q", forbidden, gotTarget)
					}
				}
				for _, want := range tc.mustHave {
					if !strings.Contains(gotTarget, want) {
						t.Errorf("persisted Target %q missing expected %q", gotTarget, want)
					}
				}
			})
		}

		// RecordDecision must never pull message body/password from Call.Arguments into Target.
		if err := rec.RecordDecision(ctx, ports.PolicyRequest{
			AccountID: accountID,
			BotID:     botID,
			RunID:     runID,
			Origin:    "person",
			Kind:      ports.ActionKindSend,
			Call: ports.ToolCall{
				ID:   "call_mail",
				Name: "mail_send",
				Arguments: json.RawMessage(`{
					"to": "finance@acme.test",
					"subject": "Confidential payroll",
					"body": "Private message body text",
					"password": "NeverPersistPassword"
				}`),
			},
		}, ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeAsk,
			Kind:    ports.ActionKindSend,
			RuleID:  "kind_always_ask",
		}); err != nil {
			t.Fatalf("RecordDecision: %v", err)
		}

		page, err := store.AuditEvents().List(ctx, ports.ListOpts{Limit: 50})
		if err != nil {
			t.Fatalf("List audit events: %v", err)
		}
		last := page.Items[len(page.Items)-1]
		if last.Target == nil || *last.Target != "finance@acme.test" {
			t.Fatalf("RecordDecision target = %v, want finance@acme.test", last.Target)
		}
		if strings.Contains(*last.Target, "Private message body") || strings.Contains(*last.Target, "NeverPersistPassword") {
			t.Fatalf("RecordDecision leaked body/password into target: %q", *last.Target)
		}
	})

	t.Run("structured_logging_pol_pol_audit", func(t *testing.T) {
		logs := logBuf.String()
		if !strings.Contains(logs, `"msg":"pol.pol_audit"`) {
			t.Fatalf("expected pol.pol_audit log entry, got:\n%s", logs)
		}
		for _, required := range []string{`"account_id":"acc_acme"`, `"bot_id":"bot_atlas"`, `"run_id":"run_redact_1"`, `"outcome":"allow"`} {
			if !strings.Contains(logs, required) {
				t.Errorf("log output missing %s", required)
			}
		}
		for _, secret := range []string{knownSecret, perCallSecret, "MyPass42", "top secret quarterly numbers", "Private message body text"} {
			if strings.Contains(logs, secret) {
				t.Errorf("log output leaked %q", secret)
			}
		}
	})

	t.Run("tenant_isolation_and_missing_account", func(t *testing.T) {
		_, err := rec.Record(ctx, audit.Entry{
			AccountID: "acc_globex",
			Tool:      "fs_read",
			Outcome:   "allow",
		})
		if !errors.Is(err, audit.ErrAuditUnavailable) || !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("cross-tenant Record = %v, want ErrAuditUnavailable + ErrConflict", err)
		}

		_, err = rec.Record(context.Background(), audit.Entry{
			Tool:    "fs_read",
			Outcome: "allow",
		})
		if !errors.Is(err, audit.ErrAuditUnavailable) || !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("missing-account Record = %v, want ErrAuditUnavailable + ErrMissingAccount", err)
		}
	})

	t.Run("concurrent_appends_verify_chain", func(t *testing.T) {
		const workers = 8
		var wg sync.WaitGroup
		errCh := make(chan error, workers)
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func(n int) {
				defer wg.Done()
				_, err := rec.Record(ctx, audit.Entry{
					AccountID: accountID,
					Actor:     "bot:bot_atlas",
					BotID:     botID,
					RunID:     fmt.Sprintf("run_conc_%02d", n),
					Tool:      "fs_read",
					Kind:      ports.ActionKindRead,
					Target:    fmt.Sprintf("/workspace/file_%d.txt", n),
					Outcome:   "allow",
				})
				if err != nil {
					errCh <- err
				}
			}(i)
		}
		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Fatalf("concurrent Record failed: %v", err)
		}

		if err := rec.Verify(ctx, accountID); err != nil {
			t.Fatalf("Verify after concurrent appends: %v", err)
		}
	})
}

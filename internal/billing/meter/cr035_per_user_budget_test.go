package meter_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/billing/meter"
	"github.com/hugo-ai/hugo/pkg/ports"
)

type fakeMailSender struct {
	mu   sync.Mutex
	sent []ports.MailMessage
}

func (f *fakeMailSender) Send(_ context.Context, msg ports.MailMessage) (ports.MailReceipt, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, msg)
	return ports.MailReceipt{}, nil
}

func (f *fakeMailSender) Sent() []ports.MailMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]ports.MailMessage, len(f.sent))
	copy(out, f.sent)
	return out
}

// TestCR035_AC3_PerUserSoftEmailOnceAndHardStopEnforcement proves CR-035 AC-3:
//   - Org-wide per-user soft budget emails a member ONCE per UTC billing period via ports.Mail.
//   - Org-wide per-user hard budget blocks further hosted inference for the over-cap member
//     (`ErrPerUserBudgetExceeded`) while another org member below the cap continues unobstructed.
//   - BYOK/local unmetered rows do not trigger the hosted per-user budget hard stop.
func TestCR035_AC3_PerUserSoftEmailOnceAndHardStopEnforcement(t *testing.T) {
	ctx := context.Background()
	clk := &mutableClock{t: time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)}
	mail := &fakeMailSender{}

	store, m := openSQLiteMeter(t, meter.WithClock(clk), meter.WithMail(mail))
	db := store.DB()

	acctID := "01J0CR350000000000000ACME1"
	userA := "01J0CR350000000000000USRA1"
	userB := "01J0CR350000000000000USRB2"
	acctCtx := ports.WithAccount(ctx, acctID)

	// Create minimal users/memberships/grants tables so email lookup & member status listing work.
	for _, ddl := range []string{
		`CREATE TABLE IF NOT EXISTS users (id TEXT PRIMARY KEY, email TEXT NOT NULL, display_name TEXT)`,
		`CREATE TABLE IF NOT EXISTS memberships (id TEXT PRIMARY KEY, account_id TEXT NOT NULL, user_id TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS grants (id TEXT PRIMARY KEY, account_id TEXT NOT NULL, user_id TEXT NOT NULL, role TEXT NOT NULL, scope_type TEXT NOT NULL)`,
		`INSERT INTO users (id, email, display_name) VALUES ('` + userA + `', 'alice@acme.test', 'Alice Member'), ('` + userB + `', 'bob@acme.test', 'Bob Member')`,
		`INSERT INTO memberships (id, account_id, user_id) VALUES ('01J0M1', '` + acctID + `', '` + userA + `'), ('01J0M2', '` + acctID + `', '` + userB + `')`,
		`INSERT INTO grants (id, account_id, user_id, role, scope_type) VALUES ('01J0G1', '` + acctID + `', '` + userA + `', 'member', 'acct'), ('01J0G2', '` + acctID + `', '` + userB + `', 'member', 'acct')`,
	} {
		if err := db.WithContext(ctx).Exec(ddl).Error; err != nil {
			t.Fatalf("exec %s: %v", ddl[:36], err)
		}
	}

	// Configure soft = $1.50 (150 cents), hard = $3.00 (300 cents).
	cfg, err := m.PerUserBudgets().PutConfig(ctx, acctID, meter.PerUserBudgetConfig{
		Enabled:         true,
		SoftBudgetCents: 150,
		HardBudgetCents: 300,
	}, nil, userA)
	if err != nil {
		t.Fatalf("PutConfig: %v", err)
	}
	if !cfg.Enabled || cfg.SoftBudgetCents != 150 || cfg.HardBudgetCents != 300 {
		t.Fatalf("unexpected cfg: %+v", cfg)
	}

	// Helper to insert a usage_ledger row directly (cost in cents = micros / 10_000).
	insertUsage := func(id, uid, hostedBy string, cents int64) {
		micros := cents * 10_000
		if err := db.WithContext(ctx).Exec(
			`INSERT INTO usage_ledger (id, account_id, at, kind, model, cost_micros, billed_cost_micros, hosted_by, user_id, outcome, tags)
			 VALUES (?, ?, ?, 'llm', 'gpt-5', ?, ?, ?, ?, 'ok', '{}')`,
			id, acctID, clk.Now(), micros, micros, hostedBy, uid,
		).Error; err != nil {
			t.Fatalf("insert usage %s: %v", id, err)
		}
	}

	// User A spends $1.00 (below $1.50 soft cap) -> allowed, 0 emails.
	insertUsage("01J0U000000000000000000001", userA, string(ports.HostedByHugoCloud), 100)
	if _, err := m.CheckPerUserBudget(acctCtx, userA, 0, ports.HostedByHugoCloud); err != nil {
		t.Fatalf("User A at $1.00 should be allowed: %v", err)
	}
	if _, err := m.PerUserBudgets().EvaluateSoftAlert(ctx, acctID, userA, clk.Now()); err != nil {
		t.Fatalf("EvaluateSoftAlert below soft: %v", err)
	}
	if got := len(mail.Sent()); got != 0 {
		t.Fatalf("sent %d emails below soft cap, want 0", got)
	}

	// User A spends another $0.75 ($1.75 total >= $1.50 soft cap) -> 1 soft alert email sent.
	insertUsage("01J0U000000000000000000002", userA, string(ports.HostedByHugoCloud), 75)
	sent, err := m.PerUserBudgets().EvaluateSoftAlert(ctx, acctID, userA, clk.Now())
	if err != nil {
		t.Fatalf("EvaluateSoftAlert above soft: %v", err)
	}
	if !sent || len(mail.Sent()) != 1 {
		t.Fatalf("expected 1 soft alert email (sent=%v, len=%d)", sent, len(mail.Sent()))
	}
	if len(mail.Sent()[0].To) == 0 || mail.Sent()[0].To[0] != "alice@acme.test" {
		t.Fatalf("email To = %v, want [alice@acme.test]", mail.Sent()[0].To)
	}

	// User A spends another $0.50 ($2.25 total, still < $3.00 hard) -> STILL only 1 email (deduped)!
	insertUsage("01J0U000000000000000000003", userA, string(ports.HostedByHugoCloud), 50)
	sentAgain, err := m.PerUserBudgets().EvaluateSoftAlert(ctx, acctID, userA, clk.Now())
	if err != nil {
		t.Fatalf("EvaluateSoftAlert repeat: %v", err)
	}
	if sentAgain || len(mail.Sent()) != 1 {
		t.Fatalf("soft alert must fire once per period; sentAgain=%v len=%d", sentAgain, len(mail.Sent()))
	}
	if _, err := m.CheckPerUserBudget(acctCtx, userA, 0, ports.HostedByHugoCloud); err != nil {
		t.Fatalf("User A at $2.25 (< $3.00 hard) should still be allowed: %v", err)
	}

	// User B adds $10.00 of BYOK usage (unmetered) + $0.50 hosted -> allowed and 0 emails for Bob.
	insertUsage("01J0U000000000000000000004", userB, string(ports.HostedByBYOK), 1000)
	insertUsage("01J0U000000000000000000005", userB, string(ports.HostedByHugoCloud), 50)
	if _, err := m.CheckPerUserBudget(acctCtx, userB, 0, ports.HostedByHugoCloud); err != nil {
		t.Fatalf("User B ($0.50 hosted + BYOK) must not be blocked: %v", err)
	}

	// User A spends another $1.00 ($3.25 total >= $3.00 hard) -> HARD STOPPED!
	insertUsage("01J0U000000000000000000006", userA, string(ports.HostedByHugoCloud), 100)
	_, err = m.CheckPerUserBudget(acctCtx, userA, 0, ports.HostedByHugoCloud)
	if !errors.Is(err, meter.ErrPerUserBudgetExceeded) {
		t.Fatalf("User A at $3.25: err = %v, want ErrPerUserBudgetExceeded", err)
	}
	// BYOK calls for User A remain allowed even after hosted hard cap is hit.
	if _, err := m.CheckPerUserBudget(acctCtx, userA, 0, ports.HostedByBYOK); err != nil {
		t.Fatalf("User A BYOK call must not be blocked by hosted hard cap: %v", err)
	}

	// User B is STILL allowed on hosted inference even though User A is hard stopped.
	if _, err := m.CheckPerUserBudget(acctCtx, userB, 0, ports.HostedByHugoCloud); err != nil {
		t.Fatalf("User B must remain unaffected when User A hits hard stop: %v", err)
	}

	// MemberStatuses reflects hard_stopped for User A and ok for User B.
	period, _, statuses, err := m.PerUserBudgets().MemberStatuses(ctx, acctID, clk.Now())
	if err != nil {
		t.Fatalf("MemberStatuses: %v", err)
	}
	if period != "2026-12" || len(statuses) != 2 {
		t.Fatalf("period=%s len(statuses)=%d, want 2026-12 and 2", period, len(statuses))
	}
	byID := map[string]meter.PerUserBudgetMember{}
	for _, st := range statuses {
		byID[st.UserID] = st
	}
	if byID[userA].Status != "hard_stopped" || byID[userA].SoftAlertSentAt == nil {
		t.Fatalf("User A status = %+v, want hard_stopped with soft_alert_sent_at", byID[userA])
	}
	if byID[userB].Status != "ok" || byID[userB].SpendCents != 50 {
		t.Fatalf("User B status = %+v, want ok with 50 cents hosted spend", byID[userB])
	}

	// Regression: reject budget cents exceeding MaxPerUserBudgetCents (prevents int64 overflow / divide-by-zero).
	if _, err := m.PerUserBudgets().PutConfig(ctx, acctID, meter.PerUserBudgetConfig{
		Enabled:         true,
		SoftBudgetCents: 1 << 60,
		HardBudgetCents: 1 << 60,
	}, nil, userA); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("overflow budget PutConfig err = %v, want ErrInvalidInput", err)
	}
}

package main

import (
	"context"
	"testing"

	"github.com/hugo-ai/hugo/internal/bot/app"
	browserrouter "github.com/hugo-ai/hugo/internal/browser/router"
	approvalsstore "github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// TestWireBotPolicy_AttachesSQLiteHashChainedAuditWriter verifies that
// wireBotPolicy configures hugod's policy engine with a SQLite-backed
// hash-chained AuditWriter so BrowserRouter.Open persists pre-dispatch
// audit_events rows before backend dispatch.
func TestWireBotPolicy_AttachesSQLiteHashChainedAuditWriter(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	t.Setenv("HUGO_DISABLE_OS_KEYCHAIN", "1")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")

	a, err := app.New(ctx, app.Config{
		DataDir:          dataDir,
		SQLiteDSN:        ":memory:",
		DisableTelemetry: true,
		Registrars: []func(*app.App) error{
			wireBotPolicy,
			browserrouter.Wire,
		},
	})
	if err != nil {
		t.Fatalf("app.New with wireBotPolicy + browserrouter.Wire: %v", err)
	}
	t.Cleanup(func() { _ = a.Close(context.Background()) })

	r := browserrouter.FromApp(a)
	if r == nil {
		t.Fatal("browserrouter.FromApp(a) = nil, want wired Router")
	}

	const acctID = "01J0000000000000000000ACME"
	const botID = "01J0SEED0000000000000B0T01"
	acctCtx := ports.WithAccount(ctx, acctID)

	// Invoke Open; even if no backend driver is registered locally, pre-dispatch
	// policy.Decide MUST run first and persist a hash-chained row to audit_events.
	_, _ = r.Open(acctCtx, browserrouter.OpenRequest{
		Route: ports.RouteRequest{
			AccountID: acctID,
			BotID:     botID,
			URL:       "https://docs.acme.test/guide",
		},
		Open: ports.BrowserOpenRequest{
			AccountID:  acctID,
			BotID:      botID,
			SiteOrigin: "https://docs.acme.test",
		},
	})

	appStore, err := approvalsstore.Open(approvalsstore.DialectSQLite, a.Store.DB(), approvalsstore.WithServiceName("hugod"))
	if err != nil {
		t.Fatalf("approvalsstore.Open(sqlite): %v", err)
	}
	if err := appStore.AuditChain().Verify(acctCtx, acctID); err != nil {
		t.Fatalf("AuditChain.Verify(%s): %v", acctID, err)
	}

	var rows []approvalsstore.AuditEvent
	if err := appStore.DB().Table("audit_events").Where("account_id = ?", acctID).Order("id ASC").Find(&rows).Error; err != nil {
		t.Fatalf("query sqlite audit_events: %v", err)
	}
	if len(rows) == 0 {
		t.Fatalf("expected >= 1 pre-dispatch audit_events row in hugod SQLite after BrowserRouter.Open, got 0")
	}
	foundBrowserOpen := false
	for _, row := range rows {
		if row.Action == "browser_open" {
			foundBrowserOpen = true
			if row.Hash == "" || row.HashPrev == "" {
				t.Errorf("audit row missing hash chain fields: hash=%q hash_prev=%q", row.Hash, row.HashPrev)
			}
		}
	}
	if !foundBrowserOpen {
		t.Fatalf("expected pre-dispatch audit_events row with action=browser_open, got %+v", rows)
	}
}
